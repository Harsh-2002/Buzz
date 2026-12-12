// Package web serves the embedded SvelteKit static build.
//
// The frontend build is copied to dist/ before the Go binary is compiled. A
// tracked .gitkeep keeps the embed directive valid when no build is present.
// Built reports false in that state and the server keeps its health-only
// behavior.
package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

// Scripts are allowed from this origin and, in an HTML document, by the SHA-256
// of each inline script it contains. There is no 'unsafe-inline' for scripts, so
// markup injected into a page cannot run, and a guest invite held in a closure
// cannot be read by injected code. Styles keep 'unsafe-inline' for the style
// attributes Svelte writes for measured geometry.
const (
	cspHead = "default-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'; object-src 'none'; "
	cspTail = "; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; " +
		"connect-src 'self'; font-src 'self'; worker-src 'self' blob:"
)

// policy builds the Content-Security-Policy for a document whose inline
// scripts have the given bodies. Identical bodies yield one source.
func policy(inline []string) string {
	var b strings.Builder
	b.WriteString(cspHead)
	b.WriteString("script-src 'self'")
	seen := make(map[string]struct{}, len(inline))
	for _, body := range inline {
		sum := sha256.Sum256([]byte(body))
		source := " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		if _, ok := seen[source]; ok {
			continue
		}
		seen[source] = struct{}{}
		b.WriteString(source)
	}
	b.WriteString(cspTail)
	return b.String()
}

// inlineScriptBodies returns the text of every <script> element that has no
// src attribute, exactly as a browser hashes it. It understands quoted
// attribute values, so a '>' inside one does not end the tag.
func inlineScriptBodies(html []byte) []string {
	var bodies []string
	lower := bytes.ToLower(html)
	for at := 0; ; {
		open := bytes.Index(lower[at:], []byte("<script"))
		if open < 0 {
			return bodies
		}
		open += at
		cursor := open + len("<script")
		if cursor >= len(html) {
			return bodies
		}
		if c := html[cursor]; c != '>' && c != '/' && c != ' ' && c != '\t' && c != '\n' && c != '\r' && c != '\f' {
			at = cursor // <scripts> or another look-alike tag
			continue
		}
		end, hasSrc := scanTag(html, cursor)
		if end < 0 {
			return bodies
		}
		close := bytes.Index(lower[end:], []byte("</script"))
		if close < 0 {
			return bodies
		}
		close += end
		if !hasSrc {
			bodies = append(bodies, string(html[end:close]))
		}
		at = close + len("</script")
	}
}

// scanTag walks the attributes of a start tag from just after its name. It
// returns the offset after the closing '>' (or -1) and whether a src attribute
// is present.
func scanTag(html []byte, from int) (end int, hasSrc bool) {
	i := from
	for i < len(html) {
		switch c := html[i]; {
		case c == '>':
			return i + 1, hasSrc
		case c == '/' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
		default:
			start := i
			for i < len(html) && !isTagSpace(html[i]) && html[i] != '=' && html[i] != '>' && html[i] != '/' {
				i++
			}
			if strings.EqualFold(string(html[start:i]), "src") {
				hasSrc = true
			}
			for i < len(html) && isTagSpace(html[i]) {
				i++
			}
			if i < len(html) && html[i] == '=' {
				i++
				for i < len(html) && isTagSpace(html[i]) {
					i++
				}
				if i < len(html) && (html[i] == '"' || html[i] == '\'') {
					quote := html[i]
					i++
					for i < len(html) && html[i] != quote {
						i++
					}
					i++
				} else {
					for i < len(html) && !isTagSpace(html[i]) && html[i] != '>' {
						i++
					}
				}
			}
			if i == start {
				i++
			}
		}
	}
	return -1, hasSrc
}

func isTagSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// policies maps every HTML document in dist to its own policy. The hashes come
// from the bytes the server sends, so they cannot drift from the build.
func policies(dist fs.FS) map[string]string {
	out := make(map[string]string)
	_ = fs.WalkDir(dist, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(strings.ToLower(name), ".html") {
			return nil
		}
		if body, readErr := fs.ReadFile(dist, name); readErr == nil {
			out[name] = policy(inlineScriptBodies(body))
		}
		return nil
	})
	return out
}

//go:embed all:dist
var embedded embed.FS

// Built reports whether a frontend shell is embedded. A marker-only dist is
// deliberately not considered built.
func Built() bool {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		return false
	}
	return built(dist)
}

func built(dist fs.FS) bool {
	for _, name := range []string{"index.html", "200.html"} {
		if _, err := fs.Stat(dist, name); err == nil {
			return true
		}
	}
	return false
}

// Handler serves the embedded build. Reserved API and health paths are never
// routed to the SPA shell, even when this handler is mounted directly.
func Handler() http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic("web: invalid embedded dist: " + err.Error())
	}
	return newHandler(dist)
}

func newHandler(dist fs.FS) http.Handler {
	index, indexErr := fs.ReadFile(dist, "index.html")
	fallback, fallbackErr := fs.ReadFile(dist, "200.html")
	files := http.FileServer(http.FS(dist))
	documents := policies(dist)
	plain := policy(nil)
	policyFor := func(name string) string {
		if p, ok := documents[name]; ok {
			return p
		}
		return plain
	}

	return compressed(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", plain)
		cleaned := "/" + strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if reservedPath(r.URL.Path) || reservedPath(cleaned) {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		name := strings.TrimPrefix(cleaned, "/")
		if name != "" && name != "." {
			if hidden(name) {
				http.NotFound(w, r)
				return
			}
			if info, err := fs.Stat(dist, name); err == nil && !info.IsDir() {
				setAssetHeaders(w.Header(), name)
				w.Header().Set("Content-Security-Policy", policyFor(name))
				files.ServeHTTP(w, r)
				return
			}
		}

		if name == "" || name == "." {
			if indexErr == nil {
				serveShell(w, r, "index.html", index, policyFor("index.html"))
				return
			}
			if fallbackErr == nil {
				serveShell(w, r, "200.html", fallback, policyFor("200.html"))
				return
			}
			http.Error(w, "UI not built", http.StatusServiceUnavailable)
			return
		}

		if assetLike(name) {
			http.NotFound(w, r)
			return
		}
		if fallbackErr == nil {
			serveShell(w, r, "200.html", fallback, policyFor("200.html"))
			return
		}
		if indexErr == nil {
			serveShell(w, r, "index.html", index, policyFor("index.html"))
			return
		}
		http.Error(w, "UI not built", http.StatusServiceUnavailable)
	}))
}

type gzipResponseWriter struct {
	http.ResponseWriter
	writer *gzip.Writer
	wrote  bool
}

func (w *gzipResponseWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	contentType, _, _ := strings.Cut(strings.ToLower(w.Header().Get("Content-Type")), ";")
	compressible := status == http.StatusOK &&
		w.Header().Get("Content-Encoding") == "" &&
		(strings.HasPrefix(contentType, "text/") ||
			contentType == "application/javascript" ||
			contentType == "application/json" ||
			contentType == "application/manifest+json" ||
			contentType == "application/xml" ||
			contentType == "image/svg+xml")
	if compressible {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Del("Content-Length")
		w.writer = gzip.NewWriter(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *gzipResponseWriter) Write(body []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.writer != nil {
		return w.writer.Write(body)
	}
	return w.ResponseWriter.Write(body)
}

func (w *gzipResponseWriter) Close() error {
	if w.writer != nil {
		return w.writer.Close()
	}
	return nil
}

func compressed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Method == http.MethodHead || r.Header.Get("Range") != "" || !acceptsGzip(r) {
			next.ServeHTTP(w, r)
			return
		}
		writer := &gzipResponseWriter{ResponseWriter: w}
		defer writer.Close()
		next.ServeHTTP(writer, r)
	})
}

func acceptsGzip(r *http.Request) bool {
	wildcard := false
	for _, value := range strings.Split(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		name, parameters, _ := strings.Cut(value, ";")
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "gzip":
			return acceptsCoding(parameters)
		case "*":
			wildcard = acceptsCoding(parameters)
		}
	}
	return wildcard
}

func acceptsCoding(parameters string) bool {
	for _, parameter := range strings.Split(parameters, ";") {
		name, value, found := strings.Cut(parameter, "=")
		if found && strings.EqualFold(strings.TrimSpace(name), "q") {
			quality, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			return err == nil && quality > 0 && quality <= 1
		}
	}
	return true
}

func reservedPath(value string) bool {
	return value == "/api" || strings.HasPrefix(value, "/api/") ||
		value == "/healthz" || strings.HasPrefix(value, "/healthz/") ||
		value == "/readyz" || strings.HasPrefix(value, "/readyz/")
}

func serveShell(w http.ResponseWriter, r *http.Request, name string, body []byte, csp string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", csp)
	if partyRoute(r.URL.Path) {
		// The guest link opens here. The page carries no guest data, but it
		// should not be indexed, kept by a cache, or restored from bfcache.
		h.Set("Cache-Control", "no-store")
		h.Set("X-Robots-Tag", "noindex, nofollow")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}

func partyRoute(value string) bool {
	cleaned := path.Clean("/" + value)
	return cleaned == "/party" || strings.HasPrefix(cleaned, "/party/")
}

func setAssetHeaders(header http.Header, name string) {
	if strings.HasPrefix(name, "_app/immutable/") {
		header.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		header.Set("Cache-Control", "no-cache")
	}
	if contentType := assetContentType(name); contentType != "" {
		header.Set("Content-Type", contentType)
	}
}

func assetContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json", ".map":
		return "application/json"
	case ".webmanifest":
		return "application/manifest+json"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".ico":
		return "image/x-icon"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".wasm":
		return "application/wasm"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".xml":
		return "application/xml"
	default:
		return ""
	}
}

func assetLike(name string) bool {
	if strings.HasPrefix(name, "_app/") || strings.HasPrefix(name, "assets/") {
		return true
	}
	return path.Ext(name) != ""
}

func hidden(name string) bool {
	for _, segment := range strings.Split(name, "/") {
		if strings.HasPrefix(segment, ".") {
			return true
		}
	}
	return false
}
