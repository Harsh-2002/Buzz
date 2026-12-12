package radio

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/secret"
)

const maxAPIKeyFileBytes = 8 << 10

func readCredentialFile(path string) (secret.Value, error) {
	if path == "" {
		return secret.Value{}, errors.New("MUSIC_RADIO_JELLYFIN_API_KEY_FILE is required")
	}
	file, err := os.Open(path)
	if err != nil {
		return secret.Value{}, fmt.Errorf("radio: open Jellyfin API key file: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return secret.Value{}, fmt.Errorf("radio: inspect Jellyfin API key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return secret.Value{}, errors.New("radio: Jellyfin API key path is not a regular file")
	}
	if info.Size() > maxAPIKeyFileBytes {
		return secret.Value{}, fmt.Errorf("radio: Jellyfin API key file exceeds %d bytes", maxAPIKeyFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxAPIKeyFileBytes+1))
	if err != nil {
		return secret.Value{}, fmt.Errorf("radio: read Jellyfin API key file: %w", err)
	}
	if len(data) > maxAPIKeyFileBytes {
		return secret.Value{}, fmt.Errorf("radio: Jellyfin API key file exceeds %d bytes", maxAPIKeyFileBytes)
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return secret.Value{}, errors.New("radio: Jellyfin API key file is empty")
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return secret.Value{}, errors.New("radio: Jellyfin API key contains invalid characters")
		}
	}
	return secret.New(value), nil
}
