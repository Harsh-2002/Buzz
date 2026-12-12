package auth

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	// KeyFileName is the persistent CSRF HMAC key inside the data directory.
	KeyFileName = "auth.key"
	keyBytes    = 32
)

// LoadOrCreateKey reads the data-directory CSRF key, creating it atomically on
// first use. The key content is never logged or included in errors.
func LoadOrCreateKey(dataDir string) ([]byte, error) {
	if dataDir == "" {
		return nil, errors.New("auth: data directory is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("auth: create data directory: %w", err)
	}
	path := filepath.Join(dataDir, KeyFileName)

	key, err := readKey(path)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	var seed [keyBytes]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return nil, fmt.Errorf("auth: generate key: %w", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return readKey(path)
	}
	if err != nil {
		return nil, fmt.Errorf("auth: create key file: %w", err)
	}
	if _, err := file.Write(seed[:]); err != nil {
		file.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("auth: write key file: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("auth: sync key file: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("auth: close key file: %w", err)
	}
	return append([]byte(nil), seed[:]...), nil
}

func readKey(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, fmt.Errorf("auth: open key file: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("auth: inspect key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("auth: key path is not a regular file")
	}
	if info.Size() != keyBytes {
		return nil, fmt.Errorf("auth: key file must be exactly %d bytes", keyBytes)
	}
	key, err := io.ReadAll(io.LimitReader(file, keyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("auth: read key file: %w", err)
	}
	if len(key) != keyBytes {
		return nil, fmt.Errorf("auth: key file must be exactly %d bytes", keyBytes)
	}
	return key, nil
}
