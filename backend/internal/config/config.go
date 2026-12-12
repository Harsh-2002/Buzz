// Package config loads the small deployment surface of the service.
//
// All values come from the environment, and only a few are needed:
// MUSIC_JELLYFIN_URL, MUSIC_PUBLIC_ORIGIN, MUSIC_ADDR, MUSIC_DATA_DIR and
// MUSIC_TRUSTED_PROXIES, plus optional Radio configuration and the
// development-only MUSIC_FIXTURES and MUSIC_FIXTURE_SEED. Limits, timeouts,
// cache sizes, recommendation tuning and
// the Jellyfin web address are fixed or derived.
// The defaults are intentionally safe: the command binds loopback, writes only
// under a data directory, and never starts a fixture upstream unless
// MUSIC_FIXTURES is explicitly enabled.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	defaultAddr    = "127.0.0.1:8090"
	defaultDataDir = "./data"
)

// Config is the resolved process configuration.
type Config struct {
	Addr    string
	DataDir string
	// JellyfinURL is the server address the backend calls.
	JellyfinURL string
	// JellyfinWebURL is the browser-facing Jellyfin Web address for the Quick
	// Connect shortcut. It is derived from JellyfinURL (empty unless that is an
	// HTTPS address, because an internal http:// name is no use to a browser).
	JellyfinWebURL string
	PublicOrigin   string
	TrustedProxies []netip.Prefix
	Fixtures       bool
	FixtureSeed    string
	Radio          RadioConfig

	// Ignored lists the removed or unknown MUSIC_* variables that were set.
	// They have no effect; the caller logs one notice so an old launch script
	// keeps working.
	Ignored []string
}

// removedVariables are settings that earlier versions read. They are ignored
// with a notice, never a failure, so an existing launch keeps working.
var removedVariables = []string{
	"MUSIC_JELLYFIN_WEB_URL",
	"MUSIC_LIBRARY_ID",
	"MUSIC_RECO_MODE",
	"MUSIC_RECO_EXPLORATION",
	"MUSIC_RECO_HALF_LIFE_DAYS",
	"MUSIC_HISTORY_RETENTION_DAYS",
	"MUSIC_PARTY_GUESTS",
	"MUSIC_PARTY_GUEST_LINK_MINUTES",
	"MUSIC_PARTY_MAX_GUESTS",
	"MUSIC_PARTY_GUEST_AUDIO",
	"MUSIC_RADIO_PUBLIC",
	"MUSIC_RADIO_JELLYFIN_ALL_AUDIO",
	"MUSIC_RADIO_JELLYFIN_ALLOW_HTTP",
}

// supportedVariables are the settings the service reads.
var supportedVariables = []string{
	"MUSIC_JELLYFIN_URL", "MUSIC_PUBLIC_ORIGIN", "MUSIC_ADDR", "MUSIC_DATA_DIR",
	"MUSIC_TRUSTED_PROXIES", "MUSIC_FIXTURES", "MUSIC_FIXTURE_SEED",
	"MUSIC_RADIO_ENABLED", "MUSIC_RADIO_JELLYFIN_API_KEY_FILE", "MUSIC_RADIO_JELLYFIN_USER_ID",
	"MUSIC_RADIO_JELLYFIN_LIBRARY_ID", "MUSIC_RADIO_CROSSFADE_FFMPEG",
}

// harnessPrefixes name variables that belong to test and deploy tooling, not to
// the service. They are not reported as unknown.
var harnessPrefixes = []string{"MUSIC_E2E_", "MUSIC_REQUIRE_", "MUSIC_CREDIT_"}

// Load reads the process environment.
func Load() (Config, error) {
	cfg, err := FromEnv(os.Getenv)
	if err != nil {
		return Config{}, err
	}
	cfg.Ignored = mergeIgnored(cfg.Ignored, unknownVariables(os.Environ()))
	return cfg, nil
}

// FromEnv resolves configuration from getenv. It is exported so tests can
// exercise the parser without mutating the process environment. It reports
// only removed variables as ignored; Load also reports unknown ones.
func FromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		Addr:         strings.TrimSpace(getenv("MUSIC_ADDR")),
		DataDir:      strings.TrimSpace(getenv("MUSIC_DATA_DIR")),
		JellyfinURL:  strings.TrimSpace(getenv("MUSIC_JELLYFIN_URL")),
		PublicOrigin: strings.TrimSpace(getenv("MUSIC_PUBLIC_ORIGIN")),
		FixtureSeed:  strings.TrimSpace(getenv("MUSIC_FIXTURE_SEED")),
	}
	for _, name := range removedVariables {
		if getenv(name) != "" {
			cfg.Ignored = append(cfg.Ignored, name)
		}
	}
	slices.Sort(cfg.Ignored)
	if cfg.Addr == "" {
		cfg.Addr = defaultAddr
	}
	if cfg.DataDir == "" {
		cfg.DataDir = defaultDataDir
	}
	if cfg.PublicOrigin == "" {
		cfg.PublicOrigin = "http://" + cfg.Addr
	}
	if normalized, err := normalizeOrigin(cfg.PublicOrigin); err != nil {
		return Config{}, err
	} else {
		cfg.PublicOrigin = normalized
	}
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return Config{}, fmt.Errorf("MUSIC_ADDR must be host:port: %w", err)
	}
	if host == "" || port == "" {
		return Config{}, errors.New("MUSIC_ADDR must name a host and port; refusing an all-interface shorthand")
	}

	raw, ok := lookup(getenv, "MUSIC_FIXTURES")
	if ok && raw != "" {
		enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return Config{}, fmt.Errorf("MUSIC_FIXTURES must be a boolean: %w", err)
		}
		cfg.Fixtures = enabled
	}
	trusted, err := parseTrustedProxies(getenv("MUSIC_TRUSTED_PROXIES"))
	if err != nil {
		return Config{}, err
	}
	cfg.TrustedProxies = trusted
	if cfg.Fixtures && cfg.FixtureSeed == "" {
		return Config{}, errors.New("MUSIC_FIXTURE_SEED is required when MUSIC_FIXTURES is enabled")
	}
	if !cfg.Fixtures && cfg.FixtureSeed != "" {
		return Config{}, errors.New("MUSIC_FIXTURE_SEED requires MUSIC_FIXTURES=1")
	}
	if cfg.JellyfinURL != "" {
		normalized, err := normalizeBaseURL(cfg.JellyfinURL)
		if err != nil {
			return Config{}, err
		}
		cfg.JellyfinURL = normalized
	}
	if cfg.Fixtures && cfg.JellyfinURL != "" {
		return Config{}, errors.New("MUSIC_JELLYFIN_URL and MUSIC_FIXTURES are mutually exclusive")
	}
	cfg.JellyfinWebURL = deriveWebURL(cfg.JellyfinURL)
	cfg.Radio, err = radioFromEnv(getenv)
	if err != nil {
		return Config{}, err
	}
	if cfg.Radio.Enabled && !cfg.Fixtures && cfg.Radio.LibraryID == "" {
		return Config{}, errors.New("MUSIC_RADIO_JELLYFIN_LIBRARY_ID must name a Jellyfin library or be set to all")
	}

	cfg.DataDir = filepath.Clean(cfg.DataDir)
	return cfg, nil
}

// deriveWebURL is the browser-facing Jellyfin Web address for MUSIC_JELLYFIN_URL.
// A server reached over http:// is usually an internal name a browser cannot
// open, so no shortcut is derived for it.
func deriveWebURL(jellyfinURL string) string {
	if !strings.HasPrefix(jellyfinURL, "https://") {
		return ""
	}
	return jellyfinURL + "/web"
}

// Warnings are conditions that start fine but are probably a mistake. The
// caller logs each one.
func (c Config) Warnings() []string {
	var out []string
	if len(c.TrustedProxies) == 0 && strings.HasPrefix(strings.ToLower(c.PublicOrigin), "https://") {
		out = append(out, "MUSIC_PUBLIC_ORIGIN is https but MUSIC_TRUSTED_PROXIES is empty: behind a "+
			"TLS-terminating proxy every client shares one set of rate limits (sign-in, Party joins); "+
			"set MUSIC_TRUSTED_PROXIES to the proxy's address")
	}
	return out
}

// unknownVariables lists MUSIC_* names in environ that the service neither
// reads nor already reports as removed, apart from test and deploy tooling.
func unknownVariables(environ []string) []string {
	var out []string
	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "MUSIC_") || value == "" || name == "MUSIC_IMAGE" ||
			slices.Contains(supportedVariables, name) || slices.Contains(removedVariables, name) {
			continue
		}
		known := false
		for _, prefix := range harnessPrefixes {
			if strings.HasPrefix(name, prefix) {
				known = true
				break
			}
		}
		if !known {
			out = append(out, name)
		}
	}
	return out
}

func mergeIgnored(a, b []string) []string {
	out := append(slices.Clone(a), b...)
	slices.Sort(out)
	return slices.Compact(out)
}

func lookup(getenv func(string) string, key string) (string, bool) {
	if getenv == nil {
		return "", false
	}
	v := getenv(key)
	return v, v != ""
}

// parseTrustedProxies accepts a comma-separated list of IP addresses and CIDR
// ranges. An empty value means no proxy is trusted, so forwarded client
// addresses are ignored. Bare IPs become single-host prefixes; prefer those
// for an exact proxy peer, because every host in a wider range may assert
// forwarded addresses. Duplicate prefixes are removed. Every-address ranges
// and unusable addresses are rejected so a typo cannot silently trust the
// whole internet.
func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]netip.Prefix, 0, len(parts))
	seen := make(map[netip.Prefix]bool, len(parts))
	for index, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			return nil, fmt.Errorf("MUSIC_TRUSTED_PROXIES entry %d is empty", index+1)
		}
		var prefix netip.Prefix
		if strings.Contains(value, "/") {
			parsed, err := netip.ParsePrefix(value)
			if err != nil {
				return nil, fmt.Errorf("MUSIC_TRUSTED_PROXIES entry %d is not a valid IP or CIDR", index+1)
			}
			if parsed != parsed.Masked() {
				return nil, fmt.Errorf("MUSIC_TRUSTED_PROXIES entry %d must use a canonical network prefix", index+1)
			}
			prefix = parsed
		} else {
			addr, err := netip.ParseAddr(value)
			if err != nil {
				return nil, fmt.Errorf("MUSIC_TRUSTED_PROXIES entry %d is not a valid IP or CIDR", index+1)
			}
			if addr.Zone() != "" {
				return nil, fmt.Errorf("MUSIC_TRUSTED_PROXIES entry %d must name a concrete proxy address or range", index+1)
			}
			addr = addr.Unmap()
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		if !prefix.IsValid() || prefix.Bits() == 0 || prefix.Addr().Is4In6() ||
			prefix.Addr().Zone() != "" || prefix.Addr().IsUnspecified() ||
			prefix.Addr().IsMulticast() {
			return nil, fmt.Errorf("MUSIC_TRUSTED_PROXIES entry %d must name a concrete proxy address or range", index+1)
		}
		if seen[prefix] {
			continue
		}
		seen[prefix] = true
		out = append(out, prefix)
	}
	return out, nil
}

// normalizeOrigin validates the exact browser origin used for Origin checks.
// It deliberately accepts no path, query, fragment, or credentials.
func normalizeOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("MUSIC_PUBLIC_ORIGIN is not a valid origin")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("MUSIC_PUBLIC_ORIGIN must use http or https")
	}
	if u.Host == "" {
		return "", errors.New("MUSIC_PUBLIC_ORIGIN must include a host")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("MUSIC_PUBLIC_ORIGIN must contain only scheme and host")
	}
	return u.Scheme + "://" + u.Host, nil
}

// normalizeBaseURL accepts an HTTP(S) Jellyfin base URL with no credentials,
// query, or fragment. A path prefix is allowed because Jellyfin may be served
// below one. Redirects are refused by the client, not rewritten here.
func normalizeBaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("MUSIC_JELLYFIN_URL is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("MUSIC_JELLYFIN_URL must use http or https")
	}
	if u.Host == "" {
		return "", errors.New("MUSIC_JELLYFIN_URL must include a host")
	}
	if u.User != nil {
		return "", errors.New("MUSIC_JELLYFIN_URL must not contain credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("MUSIC_JELLYFIN_URL must not contain a query or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}
