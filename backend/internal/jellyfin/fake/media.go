package fake

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// MPEG-1 Layer III, 128 kbps, 44.1 kHz, no CRC, no padding.
	mp3FrameBytes      = 417
	mp3SamplesPerFrame = 1152
	mp3SampleRate      = 44100
	audioGeneration    = "silent-mp3-v1"
)

var mp3FrameHeader = [4]byte{0xff, 0xfb, 0x90, 0x00}

func syntheticMP3(durationMs int) []byte {
	// Valid silent MPEG frames so a browser can decode, seek, and reconnect.
	frames := int(math.Round(float64(durationMs) * mp3SampleRate / (1000 * mp3SamplesPerFrame)))
	if frames < 1 {
		frames = 1
	}
	out := make([]byte, frames*mp3FrameBytes)
	for offset := 0; offset < len(out); offset += mp3FrameBytes {
		copy(out[offset:offset+mp3FrameBytes], mp3FrameHeader[:])
	}
	return out
}

func syntheticAudio(track *Track) []byte {
	// Supported fake tracks are valid silent MP3 frames. Unsupported codecs
	// still have deterministic opaque bytes; a transcode is a separate MP3
	// rendition produced by the fake's /universal route.
	if strings.EqualFold(track.Playback.ContentType, "audio/mpeg") {
		return syntheticMP3(track.DurationMs)
	}
	const size = 64 << 10
	seed := sha256.Sum256([]byte("music-fixture-audio\x00" + track.UpstreamID + "\x00" + track.Playback.ContentType))
	out := make([]byte, size)
	for i := range out {
		out[i] = seed[i%len(seed)]
	}
	return out
}

func strongETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func (h *Handler) audioETag(track *Track) string {
	if track == nil {
		return ""
	}
	h.mu.Lock()
	media, ok := h.audioBytes[track.UpstreamID]
	h.mu.Unlock()
	if ok {
		return media.ETag
	}
	return syntheticETag(track)
}

func syntheticETag(track *Track) string {
	sum := sha256.Sum256([]byte("music-fixture-audio\x00" + audioGeneration + "\x00" +
		track.UpstreamID + "\x00" + track.Playback.ContentType + "\x00" +
		strconv.Itoa(track.DurationMs)))
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func (h *Handler) audioBytesFor(track *Track) requestBytes {
	h.mu.Lock()
	media, ok := h.audioBytes[track.UpstreamID]
	h.mu.Unlock()
	if ok {
		return media
	}
	data := syntheticAudio(track)
	value := requestBytes{Data: data, ETag: syntheticETag(track)}
	h.mu.Lock()
	if existing, ok := h.audioBytes[track.UpstreamID]; ok {
		h.mu.Unlock()
		return existing
	}
	h.audioBytes[track.UpstreamID] = value
	h.mu.Unlock()
	return value
}

func (h *Handler) playbackInfo(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !h.checkUserQuery(w, r, user) {
		return
	}
	track := h.trackByUpstream[r.PathValue("itemID")]
	if track == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !h.visibleTrack(user, track) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ioDiscard(r.Body)
	writeJSON(w, http.StatusOK, struct {
		MediaSources  []mediaSource `json:"MediaSources"`
		PlaySessionID string        `json:"PlaySessionId"`
	}{
		MediaSources:  []mediaSource{h.trackMediaSource(track)},
		PlaySessionID: "ps-" + randomToken(12),
	})
}

func (h *Handler) audio(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	track := h.trackByUpstream[r.PathValue("itemID")]
	if track == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !h.visibleTrack(user, track) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !h.checkAudioQuery(w, r, user, track) {
		return
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("static")); raw != "" {
		if static, err := strconv.ParseBool(raw); err != nil || !static {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
	}
	media := h.audioBytesFor(track)
	serveBytes(w, r, media.Data, media.ETag, track.Playback.ContentType)
}

func (h *Handler) audioUniversal(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	track := h.trackByUpstream[r.PathValue("itemID")]
	if track == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !h.visibleTrack(user, track) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !h.checkAudioQuery(w, r, user, track) {
		return
	}
	q := r.URL.Query()
	static := false
	if raw := strings.TrimSpace(q.Get("static")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		static = parsed
	}
	if static {
		if !track.Playback.Supported {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		media := h.audioBytesFor(track)
		serveBytes(w, r, media.Data, media.ETag, track.Playback.ContentType)
		return
	}
	// /universal is a transcode route. Like Jellyfin's default device profile,
	// the fixture encodes MP3 when no explicit profile is requested.
	codec := strings.ToLower(strings.TrimSpace(q.Get("audioCodec")))
	container := strings.ToLower(strings.TrimSpace(q.Get("transcodingContainer")))
	if codec == "aac" && container == "aac" && h.isRadioRequest(r) {
		if enabled, _ := h.transcodePolicy(); !enabled {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		data := syntheticRadioAAC(track.DurationMs)
		serveBytes(w, r, data, strongETag(data), "audio/aac")
		return
	}
	if (codec != "" && codec != "mp3") || (container != "" && container != "mp3") {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	enabled, delay := h.transcodePolicy()
	if !enabled {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if delay > 0 {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(delay):
		}
	}
	data := syntheticMP3(track.DurationMs)
	serveTranscode(w, r, data, strongETag(data))
}

func (h *Handler) checkAudioQuery(w http.ResponseWriter, r *http.Request, user *User, track *Track) bool {
	q := r.URL.Query()
	if source := strings.TrimSpace(q.Get("mediaSourceId")); source != "" && source != track.MediaSourceID {
		w.WriteHeader(http.StatusNotFound)
		return false
	}
	if requested := strings.TrimSpace(q.Get("userId")); requested != "" && requested != user.UpstreamID {
		w.WriteHeader(http.StatusForbidden)
		return false
	}
	return true
}

// serveTranscode models Jellyfin's progressive transcode response: a streamed
// MP3 body with Accept-Ranges: none. Range and seek are the app's
// cached-artifact responsibility, not the upstream transcode's.
func serveTranscode(w http.ResponseWriter, r *http.Request, data []byte, etag string) {
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func serveBytes(w http.ResponseWriter, r *http.Request, data []byte, etag, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	ifRange := strings.TrimSpace(r.Header.Get("If-Range"))
	if ifRange != "" && ifRange != etag {
		rangeHeader = ""
	}
	if rangeHeader == "" {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
		return
	}
	start, end, ok := parseRange(rangeHeader, len(data))
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(data)))
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
	w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
	w.WriteHeader(http.StatusPartialContent)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data[start : end+1])
	}
}

func parseRange(header string, total int) (int, int, bool) {
	if !strings.HasPrefix(header, "bytes=") || total <= 0 {
		return 0, 0, false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(header, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	startRaw, endRaw, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, false
	}
	startRaw = strings.TrimSpace(startRaw)
	endRaw = strings.TrimSpace(endRaw)
	if startRaw == "" {
		suffix, err := strconv.Atoi(endRaw)
		if err != nil || suffix <= 0 {
			return 0, 0, false
		}
		if suffix > total {
			suffix = total
		}
		return total - suffix, total - 1, true
	}
	start, err := strconv.Atoi(startRaw)
	if err != nil || start < 0 || start >= total {
		return 0, 0, false
	}
	end := total - 1
	if endRaw != "" {
		end, err = strconv.Atoi(endRaw)
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= total {
			end = total - 1
		}
	}
	return start, end, true
}

func (h *Handler) image(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !strings.EqualFold(r.PathValue("imageType"), "Primary") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	itemID := r.PathValue("itemID")
	personID := r.PathValue("personID")
	var tag string
	if personID != "" {
		artist := h.artistByPerson[personID]
		if artist == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !h.visibleArtist(user, artist) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		tag = h.artistImageTag(user, artist)
		itemID = artist.ArtistItemID
	} else {
		var status int
		tag, status = h.imageTagForItem(user, itemID)
		if status != 0 {
			w.WriteHeader(status)
			return
		}
	}
	if tag == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if requested := strings.TrimSpace(r.URL.Query().Get("tag")); requested != "" && requested != tag {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	etag := `"` + tag + `"`
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data := h.imageBytes(itemID)
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (h *Handler) imageTagForItem(user *User, itemID string) (string, int) {
	if album := h.albumByUpstream[itemID]; album != nil {
		if !h.visibleAlbum(user, album) {
			return "", http.StatusForbidden
		}
		return album.ArtTag, 0
	}
	if track := h.trackByUpstream[itemID]; track != nil {
		if !h.visibleTrack(user, track) {
			return "", http.StatusForbidden
		}
		return h.trackImageTag(h.albumsByApp[track.AlbumAppID]), 0
	}
	if artist := h.artistByItemID[itemID]; artist != nil {
		if !h.visibleArtist(user, artist) {
			return "", http.StatusForbidden
		}
		return h.artistImageTag(user, artist), 0
	}
	return "", http.StatusNotFound
}

func (h *Handler) imageBytes(itemID string) []byte {
	h.mu.Lock()
	cached, ok := h.artBytes[itemID]
	h.mu.Unlock()
	if ok {
		return cached.Data
	}
	sum := sha256.Sum256([]byte("music-fixture-art\x00" + itemID))
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	c := color.RGBA{R: sum[0], G: sum[1], B: sum[2], A: 255}
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	data := buf.Bytes()
	h.mu.Lock()
	h.artBytes[itemID] = requestBytes{Data: data, ETag: strongETag(data)}
	h.mu.Unlock()
	return data
}

func (h *Handler) favorite(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !h.checkUserQuery(w, r, user) {
		return
	}
	itemID := r.PathValue("itemID")
	if !h.itemExists(itemID) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if h.hidden[user.UpstreamID][itemID] {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	set := r.Method == http.MethodPost
	h.mu.Lock()
	if h.favorites[user.UpstreamID] == nil {
		h.favorites[user.UpstreamID] = make(map[string]bool)
	}
	h.favorites[user.UpstreamID][itemID] = set
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, h.userDataFor(user, itemID))
}

func (h *Handler) itemExists(itemID string) bool {
	return h.albumByUpstream[itemID] != nil || h.trackByUpstream[itemID] != nil
}

func (h *Handler) userData(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !h.checkUserQuery(w, r, user) {
		return
	}
	itemID := r.PathValue("itemID")
	if !h.itemExists(itemID) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if h.hidden[user.UpstreamID][itemID] {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	writeJSON(w, http.StatusOK, h.userDataFor(user, itemID))
}

func (h *Handler) played(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !h.checkUserQuery(w, r, user) {
		return
	}
	itemID := r.PathValue("itemID")
	if !h.itemExists(itemID) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if h.hidden[user.UpstreamID][itemID] {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	h.mu.Lock()
	if h.playedItems[user.UpstreamID] == nil {
		h.playedItems[user.UpstreamID] = make(map[string]bool)
	}
	if h.playCounts[user.UpstreamID] == nil {
		h.playCounts[user.UpstreamID] = make(map[string]int)
	}
	if r.Method == http.MethodPost {
		if !h.playedItems[user.UpstreamID][itemID] {
			h.playCounts[user.UpstreamID][itemID]++
		}
		h.playedItems[user.UpstreamID][itemID] = true
	} else {
		h.playedItems[user.UpstreamID][itemID] = false
		h.playCounts[user.UpstreamID][itemID] = 0
	}
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, h.userDataFor(user, itemID))
}

type playbackReportPayload struct {
	ItemID        string `json:"ItemId"`
	MediaSourceID string `json:"MediaSourceId"`
	PlaySessionID string `json:"PlaySessionId"`
	PositionTicks *int64 `json:"PositionTicks"`
	IsPaused      *bool  `json:"IsPaused"`
	PlayMethod    string `json:"PlayMethod"`
}

func (h *Handler) playbackReport(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := h.requireUser(w, r)
		if !ok {
			return
		}
		var body playbackReportPayload
		if !decodeBody(w, r, &body) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body.ItemID = strings.TrimSpace(body.ItemID)
		if body.ItemID == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !h.itemExists(body.ItemID) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if h.hidden[user.UpstreamID][body.ItemID] {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		h.mu.Lock()
		h.reports = append(h.reports, PlaybackReport{
			Kind:          kind,
			UserID:        user.UpstreamID,
			ItemID:        body.ItemID,
			MediaSourceID: body.MediaSourceID,
			PlaySessionID: body.PlaySessionID,
			PositionTicks: body.PositionTicks,
			IsPaused:      body.IsPaused,
			PlayMethod:    body.PlayMethod,
			At:            h.now(),
		})
		h.mu.Unlock()
		writeNoContent(w)
	}
}
