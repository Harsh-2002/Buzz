package fake

import (
	"bytes"
	"errors"
	"net/http"
)

// EnableRadio gives the in-process fixture station a synthetic credential for
// the first fixture account. The same seed and visibility rules apply.
func (h *Handler) EnableRadio() (token, userID, libraryID string, err error) {
	if len(h.seed.Users) == 0 {
		return "", "", "", errors.New("Radio fixtures require a seed account")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	user := h.seed.Users[0]
	if h.radioToken == "" {
		h.radioToken = randomToken(32)
		h.tokens[h.radioToken] = tokenState{UserID: user.UpstreamID, DeviceID: "radio-fixture", Created: h.now()}
	}
	return h.radioToken, user.UpstreamID, h.seed.Library.UpstreamID, nil
}

func (h *Handler) isRadioRequest(r *http.Request) bool {
	info, ok := parseClientInfo(r.Header.Get("Authorization"))
	h.mu.Lock()
	defer h.mu.Unlock()
	return ok && h.radioToken != "" && info.Token == h.radioToken
}

func syntheticRadioAAC(durationMs int) []byte {
	// One silent stereo AAC-LC access unit in a 44.1 kHz ADTS frame.
	frame := []byte{0xff, 0xf1, 0x50, 0x80, 0x02, 0x1f, 0xfc, 0x21, 0x00, 0x49, 0x90, 0x02, 0x19, 0x00, 0x23, 0x80}
	const samplesPerFrame = 1024
	frames := max(1, (durationMs*mp3SampleRate+500*samplesPerFrame)/(1000*samplesPerFrame))
	return bytes.Repeat(frame, frames)
}
