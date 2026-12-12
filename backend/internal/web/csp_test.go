package web

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

const cspShell = `<!doctype html><html><head>
<script>window.a = 1;</script>
<script src="/_app/immutable/entry.js"></script>
<script type="application/json">{"x":1}</script>
</head><body><div>
<script>
	{ __sveltekit_x = { base: "" }; import("/_app/immutable/start.js"); }
</script>
</div></body></html>`

func cspDist(shell string) fstest.MapFS {
	return fstest.MapFS{
		"index.html":   &fstest.MapFile{Data: []byte(shell)},
		"200.html":     &fstest.MapFile{Data: []byte(shell)},
		"offline.html": &fstest.MapFile{Data: []byte("<p>offline</p>")},
		"_app/immutable/app.js": &fstest.MapFile{
			Data: []byte("console.log('music')"),
		},
	}
}

func sha(body string) string {
	sum := sha256.Sum256([]byte(body))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// directive returns the value of one CSP directive, or "" when it is absent.
func directive(csp, name string) string {
	for _, part := range strings.Split(csp, ";") {
		part = strings.TrimSpace(part)
		if part == name || strings.HasPrefix(part, name+" ") {
			return strings.TrimSpace(strings.TrimPrefix(part, name))
		}
	}
	return ""
}

// inlineScripts lists the bodies of every inline <script> in a document. It is
// deliberately independent of the production scanner so a regression in one is
// caught by the other.
var inlineScriptRE = regexp.MustCompile(`(?is)<script(\s[^>]*)?>(.*?)</script>`)

func inlineScripts(html string) []string {
	var out []string
	for _, match := range inlineScriptRE.FindAllStringSubmatch(html, -1) {
		if regexp.MustCompile(`(?i)\ssrc\s*=`).MatchString(match[1]) {
			continue
		}
		out = append(out, match[2])
	}
	return out
}

func TestShellCSPHashesInlineScriptsWithoutUnsafeInline(t *testing.T) {
	handler := newHandler(cspDist(cspShell))
	for _, target := range []string{"/", "/party?room=r&guest=1", "/library/albums", "/200.html"} {
		recorder := serve(t, handler, http.MethodGet, target)
		csp := recorder.Header().Get("Content-Security-Policy")
		script := directive(csp, "script-src")
		if script == "" {
			t.Fatalf("%s: CSP has no script-src: %q", target, csp)
		}
		if strings.Contains(script, "'unsafe-inline'") {
			t.Fatalf("%s: script-src allows unsafe-inline: %q", target, script)
		}
		if strings.Contains(script, "'unsafe-eval'") || strings.Contains(script, "*") {
			t.Fatalf("%s: script-src is too broad: %q", target, script)
		}
		scripts := inlineScripts(recorder.Body.String())
		if len(scripts) < 3 {
			t.Fatalf("%s: test shell lost its inline scripts: %d", target, len(scripts))
		}
		for _, body := range scripts {
			if !strings.Contains(script, sha(body)) {
				t.Fatalf("%s: inline script %q is not hashed in %q", target, body, script)
			}
		}
		if !strings.Contains(script, "'self'") {
			t.Fatalf("%s: script-src lost 'self': %q", target, script)
		}
	}
}

func TestShellCSPKeepsTheRestOfThePolicy(t *testing.T) {
	recorder := serve(t, newHandler(cspDist(cspShell)), http.MethodGet, "/")
	csp := recorder.Header().Get("Content-Security-Policy")
	for name, want := range map[string]string{
		"default-src":     "'self'",
		"base-uri":        "'self'",
		"form-action":     "'self'",
		"frame-ancestors": "'none'",
		"object-src":      "'none'",
		"style-src":       "'self' 'unsafe-inline'",
		"img-src":         "'self' data: blob:",
		"media-src":       "'self' blob:",
		"connect-src":     "'self'",
		"font-src":        "'self'",
		"worker-src":      "'self' blob:",
	} {
		if got := directive(csp, name); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
}

// A shell the service worker precaches is fetched by name. It must carry the
// same hashes as the navigations, or the offline copy cannot run.
func TestPrecachedShellFilesCarryTheirOwnHashes(t *testing.T) {
	handler := newHandler(cspDist(cspShell))
	for _, target := range []string{"/200.html", "/index.html"} {
		recorder := serve(t, handler, http.MethodGet, target)
		// http.FileServer redirects /index.html to ./; follow its intent.
		if recorder.Code == http.StatusMovedPermanently {
			continue
		}
		script := directive(recorder.Header().Get("Content-Security-Policy"), "script-src")
		for _, body := range inlineScripts(recorder.Body.String()) {
			if !strings.Contains(script, sha(body)) {
				t.Fatalf("%s: missing hash for %q in %q", target, body, script)
			}
		}
	}
}

func TestPolicyFollowsTheDocumentNotTheRequest(t *testing.T) {
	dist := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte(`<script>one()</script>`)},
		"200.html":   &fstest.MapFile{Data: []byte(`<script>two()</script>`)},
	}
	handler := newHandler(dist)
	root := directive(serve(t, handler, http.MethodGet, "/").Header().Get("Content-Security-Policy"), "script-src")
	deep := directive(serve(t, handler, http.MethodGet, "/library").Header().Get("Content-Security-Policy"), "script-src")
	if !strings.Contains(root, sha("one()")) || strings.Contains(root, sha("two()")) {
		t.Fatalf("root policy = %q", root)
	}
	if !strings.Contains(deep, sha("two()")) || strings.Contains(deep, sha("one()")) {
		t.Fatalf("fallback policy = %q", deep)
	}
}

func TestAssetsNeverGainInlineScriptAllowances(t *testing.T) {
	handler := newHandler(cspDist(cspShell))
	for _, target := range []string{"/_app/immutable/app.js", "/offline.html", "/missing"} {
		recorder := serve(t, handler, http.MethodGet, target)
		script := directive(recorder.Header().Get("Content-Security-Policy"), "script-src")
		if strings.Contains(script, "'unsafe-inline'") || script == "" {
			t.Fatalf("%s: script-src = %q", target, script)
		}
	}
}

func TestShellWithoutInlineScriptsStillHasStrictPolicy(t *testing.T) {
	recorder := serve(t, newHandler(fstest.MapFS{
		"200.html": &fstest.MapFile{Data: []byte("<p>no scripts</p>")},
	}), http.MethodGet, "/")
	if got := directive(recorder.Header().Get("Content-Security-Policy"), "script-src"); got != "'self'" {
		t.Fatalf("script-src = %q", got)
	}
}

func TestGuestRouteShellIsPrivateAndUnindexed(t *testing.T) {
	handler := newHandler(cspDist(cspShell))
	for _, target := range []string{"/party", "/party/", "/party?room=r&guest=1", "/party/anything"} {
		recorder := serve(t, handler, http.MethodGet, target)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d", target, recorder.Code)
		}
		if got := recorder.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("%s Referrer-Policy = %q", target, got)
		}
		if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s Cache-Control = %q", target, got)
		}
		if got := recorder.Header().Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Fatalf("%s X-Robots-Tag = %q", target, got)
		}
		if got := recorder.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("%s Content-Type = %q", target, got)
		}
	}
}

func TestOtherShellRoutesKeepNoCacheAndAreNotMarkedNoindex(t *testing.T) {
	handler := newHandler(cspDist(cspShell))
	for _, target := range []string{"/", "/library/albums", "/partyline"} {
		recorder := serve(t, handler, http.MethodGet, target)
		if got := recorder.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("%s Cache-Control = %q", target, got)
		}
		if got := recorder.Header().Get("X-Robots-Tag"); got != "" {
			t.Fatalf("%s X-Robots-Tag = %q", target, got)
		}
		if got := recorder.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("%s Referrer-Policy = %q", target, got)
		}
	}
}

func TestInlineScriptScanner(t *testing.T) {
	cases := []struct {
		name string
		html string
		want []string
	}{
		{"plain", `<script>a()</script>`, []string{"a()"}},
		{"attributes", `<script type="module" nonce="x">b()</script>`, []string{"b()"}},
		{"upper case", `<SCRIPT>c()</SCRIPT>`, []string{"c()"}},
		{"external", `<script src="/a.js"></script>`, nil},
		{"external with body", `<script defer src='/a.js'>ignored()</script>`, nil},
		{"src in data attribute", `<script data-src="x">d()</script>`, []string{"d()"}},
		{"gt in attribute", `<script data-x="a>b">e()</script>`, []string{"e()"}},
		{"look alike tag", `<scripts>f()</scripts>`, nil},
		{"two", "<script>g()</script>\n<script>\n\th()\n</script>", []string{"g()", "\n\th()\n"}},
		{"empty", `<script></script>`, []string{""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := inlineScriptBodies([]byte(tc.html))
			if len(got) != len(tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
			}
		})
	}
}

// When the UI is embedded, the real shell must be fully covered: every inline
// script hashed, no inline event handlers or javascript: URLs that a hash
// cannot cover, and no unsafe-inline for scripts. A new inline script added to
// app.html is picked up automatically; this fails if the scanner and the
// browser's view of the document ever disagree.
func TestEmbeddedShellIsFullyCovered(t *testing.T) {
	if !Built() {
		t.Skip("no embedded frontend build; run make build")
	}
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		t.Fatal(err)
	}
	handler := newHandler(dist)
	for _, target := range []string{"/", "/party?room=r&guest=1", "/settings", "/200.html"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d", target, recorder.Code)
		}
		body := recorder.Body.String()
		script := directive(recorder.Header().Get("Content-Security-Policy"), "script-src")
		if strings.Contains(script, "'unsafe-inline'") {
			t.Fatalf("%s: script-src allows unsafe-inline: %q", target, script)
		}
		scripts := inlineScripts(body)
		if len(scripts) == 0 {
			t.Fatalf("%s: the real shell has no inline scripts; the scan is not running", target)
		}
		for _, inline := range scripts {
			if !strings.Contains(script, sha(inline)) {
				t.Fatalf("%s: unhashed inline script starting %q", target, firstLine(inline))
			}
		}
		if regexp.MustCompile(`(?i)<[a-z][^>]*\son[a-z]+\s*=`).MatchString(body) {
			t.Fatalf("%s: the shell has an inline event handler, which the policy blocks", target)
		}
		if regexp.MustCompile(`(?i)(href|src|action)\s*=\s*["']\s*javascript:`).MatchString(body) {
			t.Fatalf("%s: the shell has a javascript: URL, which the policy blocks", target)
		}
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}
