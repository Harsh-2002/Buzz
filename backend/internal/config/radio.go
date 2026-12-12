package config

import (
	"errors"
	"strconv"
	"strings"
)

// RadioConfig selects the station and its read-only Jellyfin catalog source.
// It uses the same Jellyfin address and public origin as Music.
type RadioConfig struct {
	Enabled    bool
	APIKeyFile string
	UserID     string
	// LibraryID is a Jellyfin library ID, or the explicit value "all".
	LibraryID     string
	CrossfadePath string
}

func radioFromEnv(getenv func(string) string) (RadioConfig, error) {
	cfg := RadioConfig{
		APIKeyFile:    strings.TrimSpace(getenv("MUSIC_RADIO_JELLYFIN_API_KEY_FILE")),
		UserID:        strings.TrimSpace(getenv("MUSIC_RADIO_JELLYFIN_USER_ID")),
		LibraryID:     strings.TrimSpace(getenv("MUSIC_RADIO_JELLYFIN_LIBRARY_ID")),
		CrossfadePath: strings.TrimSpace(getenv("MUSIC_RADIO_CROSSFADE_FFMPEG")),
	}
	if raw := strings.TrimSpace(getenv("MUSIC_RADIO_ENABLED")); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return RadioConfig{}, errors.New("MUSIC_RADIO_ENABLED must be a boolean")
		}
		cfg.Enabled = enabled
	}
	return cfg, nil
}
