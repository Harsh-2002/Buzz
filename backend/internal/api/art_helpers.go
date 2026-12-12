package api

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"strconv"
	"strings"
)

const maxArtPixels = 40_000_000

func artWidth(r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("w"))
	if raw == "" {
		return 320, true
	}
	width, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	switch width {
	case 160, 320, 640, 1024:
		return width, true
	default:
		return 0, false
	}
}

func itoa(value int) string { return strconv.Itoa(value) }

func validateImage(data []byte, upstreamType string) (string, error) {
	if strings.Contains(strings.ToLower(upstreamType), "svg") {
		return "", errors.New("svg is not allowed")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > maxArtPixels {
		return "", errors.New("image dimensions are invalid")
	}
	switch format {
	case "jpeg":
		return "image/jpeg", nil
	case "png":
		return "image/png", nil
	default:
		return "", errors.New("unsupported image format")
	}
}
