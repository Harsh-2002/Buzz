package config

import (
	"fmt"
	"strconv"
	"strings"
)

// RadioConfig selects the station and its read-only Jellyfin catalog source.
// It uses the same Jellyfin address and public origin as Music.
type RadioConfig struct {
	Enabled       bool
	Public        bool
	APIKeyFile    string
	UserID        string
	LibraryID     string
	AllAudio      bool
	AllowHTTP     bool
	CrossfadePath string
}

func radioFromEnv(getenv func(string) string) (RadioConfig, error) {
	var cfg RadioConfig
	for _, setting := range []struct {
		name  string
		value *bool
	}{
		{"MUSIC_RADIO_ENABLED", &cfg.Enabled},
		{"MUSIC_RADIO_PUBLIC", &cfg.Public},
		{"MUSIC_RADIO_JELLYFIN_ALL_AUDIO", &cfg.AllAudio},
		{"MUSIC_RADIO_JELLYFIN_ALLOW_HTTP", &cfg.AllowHTTP},
	} {
		raw := strings.TrimSpace(getenv(setting.name))
		if raw == "" {
			continue
		}
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return RadioConfig{}, fmt.Errorf("%s must be a boolean", setting.name)
		}
		*setting.value = parsed
	}
	cfg.APIKeyFile = strings.TrimSpace(getenv("MUSIC_RADIO_JELLYFIN_API_KEY_FILE"))
	cfg.UserID = strings.TrimSpace(getenv("MUSIC_RADIO_JELLYFIN_USER_ID"))
	cfg.LibraryID = strings.TrimSpace(getenv("MUSIC_RADIO_JELLYFIN_LIBRARY_ID"))
	cfg.CrossfadePath = strings.TrimSpace(getenv("MUSIC_RADIO_CROSSFADE_FFMPEG"))
	return cfg, nil
}
