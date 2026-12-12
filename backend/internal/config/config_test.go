package config

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestDefaultsAreProductionSafe(t *testing.T) {
	cfg, err := FromEnv(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:8090" {
		t.Fatalf("addr = %q", cfg.Addr)
	}
	if cfg.Fixtures {
		t.Fatal("fixtures are enabled by default")
	}
	if cfg.JellyfinURL != "" {
		t.Fatalf("unexpected Jellyfin URL %q", cfg.JellyfinURL)
	}
	if cfg.PublicOrigin != "http://127.0.0.1:8090" {
		t.Fatalf("default origin = %q", cfg.PublicOrigin)
	}
	if len(cfg.TrustedProxies) != 0 {
		t.Fatalf("trusted proxies = %v, want none", cfg.TrustedProxies)
	}
}

func TestFixtureModeRequiresExplicitSeed(t *testing.T) {
	if _, err := FromEnv(env(map[string]string{"MUSIC_FIXTURES": "true"})); err == nil {
		t.Fatal("fixture mode without a seed was accepted")
	}
	if _, err := FromEnv(env(map[string]string{"MUSIC_FIXTURE_SEED": "/tmp/seed.json"})); err == nil {
		t.Fatal("seed without fixture mode was accepted")
	}
	cfg, err := FromEnv(env(map[string]string{
		"MUSIC_FIXTURES":     "true",
		"MUSIC_FIXTURE_SEED": "/tmp/seed.json",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Fixtures || cfg.FixtureSeed != "/tmp/seed.json" {
		t.Fatalf("fixture config = %+v", cfg)
	}
}

func TestFixtureAndJellyfinURLAreExclusive(t *testing.T) {
	_, err := FromEnv(env(map[string]string{
		"MUSIC_FIXTURES":     "true",
		"MUSIC_FIXTURE_SEED": "/tmp/seed.json",
		"MUSIC_JELLYFIN_URL": "https://jellyfin.example",
	}))
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("err = %v", err)
	}
}

func TestJellyfinURLValidation(t *testing.T) {
	for _, raw := range []string{
		"http://",
		"ftp://jellyfin.example",
		"https://user:pass@jellyfin.example",
		"https://jellyfin.example/?x=1",
		"https://jellyfin.example/#fragment",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := FromEnv(env(map[string]string{"MUSIC_JELLYFIN_URL": raw})); err == nil {
				t.Fatalf("accepted invalid URL %q", raw)
			}
		})
	}
	cfg, err := FromEnv(env(map[string]string{"MUSIC_JELLYFIN_URL": "https://jellyfin.example/jf/"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.JellyfinURL != "https://jellyfin.example/jf" {
		t.Fatalf("normalized URL = %q", cfg.JellyfinURL)
	}
}

func TestInvalidURLDoesNotEchoCredentials(t *testing.T) {
	_, err := FromEnv(env(map[string]string{"MUSIC_JELLYFIN_URL": "://user:secret@jellyfin.example"}))
	if err == nil {
		t.Fatal("invalid URL accepted")
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "user") {
		t.Fatalf("error echoed credentials: %v", err)
	}
}

func TestAddrValidation(t *testing.T) {
	if _, err := FromEnv(env(map[string]string{"MUSIC_ADDR": "not-an-address"})); err == nil {
		t.Fatal("invalid address accepted")
	}
	if _, err := FromEnv(env(map[string]string{"MUSIC_ADDR": ":8090"})); err == nil {
		t.Fatal("all-interface shorthand accepted without an explicit host")
	}
	if _, err := FromEnv(env(map[string]string{"MUSIC_ADDR": "0.0.0.0:8090"})); err != nil {
		t.Fatal(err)
	}
}

func TestPublicOriginValidation(t *testing.T) {
	cfg, err := FromEnv(env(map[string]string{"MUSIC_PUBLIC_ORIGIN": "https://music.example/"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicOrigin != "https://music.example" {
		t.Fatalf("origin = %q", cfg.PublicOrigin)
	}
	for _, value := range []string{"ftp://music.example", "https://music.example/path", "https://music.example/?q=1"} {
		if _, err := FromEnv(env(map[string]string{"MUSIC_PUBLIC_ORIGIN": value})); err == nil {
			t.Fatalf("accepted invalid origin %q", value)
		}
	}
}

func TestBooleanParsing(t *testing.T) {
	if _, err := FromEnv(env(map[string]string{"MUSIC_FIXTURES": "sometimes"})); err == nil {
		t.Fatal("invalid boolean accepted")
	}
}

func TestTrustedProxiesParsing(t *testing.T) {
	cfg, err := FromEnv(env(map[string]string{
		"MUSIC_TRUSTED_PROXIES": " 127.0.0.1, 192.0.2.0/24, ::1, 127.0.0.1/32 ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.1/32"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("::1/128"),
	}
	if len(cfg.TrustedProxies) != len(want) {
		t.Fatalf("trusted proxies = %v, want %v", cfg.TrustedProxies, want)
	}
	for i := range want {
		if cfg.TrustedProxies[i] != want[i] {
			t.Fatalf("trusted proxy %d = %s, want %s", i, cfg.TrustedProxies[i], want[i])
		}
	}
}

func TestTrustedProxiesRejectInvalidValues(t *testing.T) {
	for _, raw := range []string{
		"not-an-ip",
		"10.0.0.0/33",
		"10.0.0.1,,10.0.0.2",
		"10.0.0.1,",
		",10.0.0.1",
		"0.0.0.0/0",
		"::/0",
		"192.0.2.5/24",
		"0.0.0.0",
		"ff02::1",
		"fe80::1%eth0",
		"::ffff:10.0.0.0/104",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := FromEnv(env(map[string]string{"MUSIC_TRUSTED_PROXIES": raw})); err == nil {
				t.Fatalf("accepted invalid trusted proxies %q", raw)
			}
		})
	}
}

// The service reads only the essential variables. Everything that used to be a
// knob is a constant or derived, and an old launch script that still sets one
// keeps working: the variable is ignored, never a failure, and reported once.
func TestRemovedVariablesAreIgnoredWithANotice(t *testing.T) {
	values := map[string]string{
		"MUSIC_JELLYFIN_URL":              "https://jellyfin.example",
		"MUSIC_JELLYFIN_WEB_URL":          "https://jellyfin.example/web/",
		"MUSIC_LIBRARY_ID":                "lib-1",
		"MUSIC_RECO_MODE":                 "neural", // would have been invalid
		"MUSIC_RECO_EXPLORATION":          "9",
		"MUSIC_RECO_HALF_LIFE_DAYS":       "1",
		"MUSIC_HISTORY_RETENTION_DAYS":    "forever",
		"MUSIC_PARTY_GUESTS":              "maybe",
		"MUSIC_PARTY_GUEST_LINK_MINUTES":  "two hours",
		"MUSIC_PARTY_MAX_GUESTS":          "700",
		"MUSIC_PARTY_GUEST_AUDIO":         "yes please",
		"MUSIC_RADIO_PUBLIC":              "legacy",
		"MUSIC_RADIO_JELLYFIN_ALLOW_HTTP": "legacy",
		"MUSIC_RADIO_JELLYFIN_ALL_AUDIO":  "legacy",
	}
	cfg, err := FromEnv(env(values))
	if err != nil {
		t.Fatalf("a removed variable broke startup: %v", err)
	}
	for name := range values {
		if name == "MUSIC_JELLYFIN_URL" {
			continue
		}
		if !slices.Contains(cfg.Ignored, name) {
			t.Fatalf("%s was not reported as ignored: %v", name, cfg.Ignored)
		}
	}
	if slices.Contains(cfg.Ignored, "MUSIC_JELLYFIN_URL") {
		t.Fatal("a supported variable was reported as ignored")
	}
	if !slices.IsSorted(cfg.Ignored) {
		t.Fatalf("ignored list is not stable: %v", cfg.Ignored)
	}
	// An unset removed variable is not mentioned.
	cfg, err = FromEnv(env(map[string]string{"MUSIC_JELLYFIN_URL": "https://jellyfin.example"}))
	if err != nil || len(cfg.Ignored) != 0 {
		t.Fatalf("ignored = %v, %v; want none", cfg.Ignored, err)
	}
}

func TestRadioRequiresExplicitCatalogScope(t *testing.T) {
	settings := map[string]string{
		"MUSIC_RADIO_ENABLED":            "1",
		"MUSIC_RADIO_JELLYFIN_ALL_AUDIO": "1",
	}
	if _, err := FromEnv(env(settings)); err == nil || !strings.Contains(err.Error(), "MUSIC_RADIO_JELLYFIN_LIBRARY_ID") {
		t.Fatalf("missing explicit station scope = %v", err)
	}
	for _, scope := range []string{"all", "library-1"} {
		settings["MUSIC_RADIO_JELLYFIN_LIBRARY_ID"] = scope
		cfg, err := FromEnv(env(settings))
		if err != nil || !cfg.Radio.Enabled || cfg.Radio.LibraryID != scope {
			t.Fatalf("station scope %q: %+v, %v", scope, cfg.Radio, err)
		}
	}
}

func TestUnknownVariablesAreReportedExceptToolingOnes(t *testing.T) {
	got := unknownVariables([]string{
		"MUSIC_JELLYFIN_URL=https://jellyfin.example", // supported
		"MUSIC_PARTY_GUESTS=1",                        // removed: reported by FromEnv instead
		"MUSIC_E2E_BASE=http://x",                     // test tooling
		"MUSIC_REQUIRE_FIXTURE_SEED=1",                // test tooling
		"MUSIC_SOMETHING_NEW=1",                       // unknown
		"MUSIC_EMPTY=",                                // unset
		"HOME=/home/x",
	})
	if len(got) != 1 || got[0] != "MUSIC_SOMETHING_NEW" {
		t.Fatalf("unknown = %v, want [MUSIC_SOMETHING_NEW]", got)
	}
}

func TestJellyfinWebURLIsDerived(t *testing.T) {
	cfg, err := FromEnv(env(map[string]string{"MUSIC_JELLYFIN_URL": "https://jellyfin.example/jf/"}))
	if err != nil || cfg.JellyfinWebURL != "https://jellyfin.example/jf/web" {
		t.Fatalf("web url = %q, %v", cfg.JellyfinWebURL, err)
	}
	// An internal http:// name is no use to a browser, so no shortcut.
	cfg, err = FromEnv(env(map[string]string{"MUSIC_JELLYFIN_URL": "http://jellyfin:8096"}))
	if err != nil || cfg.JellyfinWebURL != "" {
		t.Fatalf("web url = %q, %v; want none for http", cfg.JellyfinWebURL, err)
	}
	// The removed override is ignored, not honoured.
	cfg, err = FromEnv(env(map[string]string{
		"MUSIC_JELLYFIN_URL": "https://jellyfin.example", "MUSIC_JELLYFIN_WEB_URL": "https://elsewhere.example/web",
	}))
	if err != nil || cfg.JellyfinWebURL != "https://jellyfin.example/web" {
		t.Fatalf("web url = %q, %v", cfg.JellyfinWebURL, err)
	}
}

// Public rooms are a per-room host choice. The one startup condition left is a
// warning, not a refusal: behind a TLS-terminating proxy without a trusted
// proxy every client shares one set of rate limits.
func TestWarnsButStartsBehindHTTPSWithoutTrustedProxies(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"https origin":           {"MUSIC_PUBLIC_ORIGIN": "https://music.example"},
		"https origin with path": {"MUSIC_PUBLIC_ORIGIN": "https://music.example/"},
		"upper-case scheme":      {"MUSIC_PUBLIC_ORIGIN": "HTTPS://music.example"},
	} {
		cfg, err := FromEnv(env(values))
		if err != nil {
			t.Fatalf("%s: refused to start: %v", name, err)
		}
		warnings := cfg.Warnings()
		if len(warnings) != 1 || !strings.Contains(warnings[0], "MUSIC_TRUSTED_PROXIES") {
			t.Fatalf("%s: warnings = %v, want one naming MUSIC_TRUSTED_PROXIES", name, warnings)
		}
	}
	for name, values := range map[string]map[string]string{
		"trusted proxy set": {"MUSIC_PUBLIC_ORIGIN": "https://music.example", "MUSIC_TRUSTED_PROXIES": "192.0.2.5"},
		"plain http dev":    {"MUSIC_PUBLIC_ORIGIN": "http://127.0.0.1:8090"},
		"default origin":    nil,
	} {
		cfg, err := FromEnv(env(values))
		if err != nil || len(cfg.Warnings()) != 0 {
			t.Fatalf("%s: %v, warnings %v; want none", name, err, cfg.Warnings())
		}
	}
}
