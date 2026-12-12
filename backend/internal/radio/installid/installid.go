// Package installid persists the Jellyfin device identity for this data
// directory. The value is not a credential, but it is private deployment
// metadata and should remain stable across restarts.
package installid

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// FileName is the installation identity file inside the data directory.
	FileName = "install-id"
	idBytes  = 16
)

// LoadOrCreate reads the stable installation ID, creating it atomically on
// first use.
func LoadOrCreate(dataDir string) (string, error) {
	if dataDir == "" {
		return "", errors.New("installid: data directory is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", fmt.Errorf("installid: create data directory: %w", err)
	}
	path := filepath.Join(dataDir, FileName)
	value, err := read(path)
	if err == nil {
		return value, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	var raw [idBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("installid: generate: %w", err)
	}
	encoded := hex.EncodeToString(raw[:])
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return read(path)
	}
	if err != nil {
		return "", fmt.Errorf("installid: create file: %w", err)
	}
	if _, err := io.WriteString(file, encoded+"\n"); err != nil {
		file.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("installid: write file: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("installid: sync file: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("installid: close file: %w", err)
	}
	return encoded, nil
}

func read(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", os.ErrNotExist
		}
		return "", fmt.Errorf("installid: open file: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("installid: inspect file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("installid: path is not a regular file")
	}
	if info.Size() > 128 {
		return "", errors.New("installid: file is too large")
	}
	body, err := io.ReadAll(io.LimitReader(file, 129))
	if err != nil {
		return "", fmt.Errorf("installid: read file: %w", err)
	}
	value := strings.TrimSpace(string(body))
	if len(value) != idBytes*2 {
		return "", fmt.Errorf("installid: expected %d hex characters", idBytes*2)
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", errors.New("installid: value is not hexadecimal")
	}
	return strings.ToLower(value), nil
}
