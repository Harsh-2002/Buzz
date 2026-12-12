package radio

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/auth"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/playout"
)

type playbackRequest struct {
	Transports []string `json:"transports"`
	Prefer     string   `json:"prefer,omitempty"`
	Presence   bool     `json:"presence,omitempty"`
}

type playbackResponse struct {
	Transport      string `json:"transport"`
	URL            string `json:"url"`
	Epoch          string `json:"epoch"`
	ServerTimeMs   int64  `json:"serverTimeMs"`
	LiveSample     int64  `json:"liveSample"`
	TargetDelayMs  int    `json:"targetDelayMs"`
	StartSample    int64  `json:"startSample"`
	PrimingSamples int    `json:"primingSamples"`
	Handle         string `json:"handle,omitempty"`
}

func (a *api) negotiatePlayback(w http.ResponseWriter, r *http.Request) {
	identity, _, ok := a.requireMutation(w, r)
	if !ok {
		return
	}
	if a.playout == nil {
		writeError(w, http.StatusServiceUnavailable, "warming", "audio is not ready")
		return
	}
	if !requireJSON(w, r) {
		return
	}
	var request playbackRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	transport, ok := selectTransport(request.Transports, request.Prefer)
	if !ok {
		writeError(w, http.StatusNotAcceptable, "no_transport", "no supported playback transport")
		return
	}
	info := a.playout.PlaybackInfo()
	if !info.Ready {
		writeError(w, http.StatusServiceUnavailable, "warming", "audio is warming up")
		return
	}
	response := playbackResponse{
		Transport:      transport,
		Epoch:          a.epoch,
		ServerTimeMs:   time.Now().UTC().UnixMilli(),
		LiveSample:     info.LiveSample,
		TargetDelayMs:  a.playout.TargetDelayMS(),
		StartSample:    info.StartSample,
		PrimingSamples: 0,
	}
	switch transport {
	case "aac-native", "aac-mse":
		lease, err := a.playout.AcquireHLSLease(identity.Session.ID)
		if err != nil {
			var limit *playout.LimitError
			if errors.As(err, &limit) {
				w.Header().Set("Retry-After", retryAfterSeconds(limit.RetryAfter))
				writeError(w, http.StatusTooManyRequests, "hls_lease_limit", "too many HLS leases")
				return
			}
			a.logger.Error("hls lease failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "playback unavailable")
			return
		}
		response.URL = "/radio/live/" + a.epoch + "/aac.m3u8?lease=" + url.QueryEscape(lease)
		response.Handle = newPlaybackHandle()
		if request.Presence {
			a.playout.EnableHLSPresence(identity.Session.ID, lease, response.Handle)
		}
	case "mp3":
		handle, _, err := a.playout.NegotiateMP3(identity.Session.ID)
		if err != nil {
			var limit *playout.LimitError
			if errors.As(err, &limit) {
				rejectCapacity(w, "mp3_handle_limit", "too many MP3 handles", limit.RetryAfter)
				return
			}
			a.logger.Error("mp3 negotiation failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "warming", "mp3 is not ready")
			return
		}
		response.URL = "/radio/live/" + a.epoch + "/mp3/" + handle
		response.Handle = handle
		if request.Presence {
			a.playout.EnableMP3Presence(identity.Session.ID, handle)
		}
	default:
		writeError(w, http.StatusNotAcceptable, "no_transport", "no supported playback transport")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *api) playbackPresence(w http.ResponseWriter, r *http.Request) {
	identity, _, ok := a.requireMutation(w, r)
	if !ok || !requireJSON(w, r) {
		return
	}
	var request struct {
		Sequence int64 `json:"sequence"`
		Playing  *bool `json:"playing"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.Sequence <= 0 || request.Playing == nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_payload", "positive sequence and playing are required")
		return
	}
	if a.playout != nil {
		a.playout.SetListenerPlaying(identity.Session.ID, r.PathValue("handle"), request.Sequence, *request.Playing)
	}
	w.WriteHeader(http.StatusNoContent)
}

func newPlaybackHandle() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("aac_%d", time.Now().UnixNano())
	}
	return "aac_" + hex.EncodeToString(raw[:])
}

func selectTransport(transports []string, prefer string) (string, bool) {
	supported := make(map[string]bool)
	for _, transport := range transports {
		switch transport {
		case "aac-native", "aac-mse", "mp3":
			supported[transport] = true
		}
	}
	if prefer == "mp3" && supported["mp3"] {
		return "mp3", true
	}
	for _, transport := range []string{"aac-native", "aac-mse", "mp3"} {
		if supported[transport] {
			return transport, true
		}
	}
	return "", false
}

func (a *api) aacPlaylist(w http.ResponseWriter, r *http.Request) {
	identity, ok := a.mediaIdentity(w, r)
	if !ok {
		return
	}
	if r.PathValue("epoch") != a.epoch {
		http.Error(w, "epoch gone", http.StatusGone)
		return
	}
	if a.playout == nil {
		http.Error(w, "warming", http.StatusServiceUnavailable)
		return
	}
	lease := r.URL.Query().Get("lease")
	if !a.requireHLSRequest(w, identity, lease, hlsRequestKind(r, playout.HLSPlaylist)) {
		return
	}
	segments := a.playout.DelayedSegments(12)
	if len(segments) == 0 {
		http.Error(w, "warming", http.StatusServiceUnavailable)
		return
	}
	epochStart := a.playout.EpochStartMS()
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, "#EXTM3U\n")
	_, _ = io.WriteString(w, "#EXT-X-VERSION:3\n")
	_, _ = io.WriteString(w, "#EXT-X-TARGETDURATION:3\n")
	_, _ = fmt.Fprintf(w, "#EXT-X-MEDIA-SEQUENCE:%d\n", segments[0].Sequence)
	discontinuity := segments[0].Discontinuity
	if discontinuity > 0 {
		_, _ = fmt.Fprintf(w, "#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", discontinuity)
	}
	for _, segment := range segments {
		if segment.Discontinuity != discontinuity {
			_, _ = io.WriteString(w, "#EXT-X-DISCONTINUITY\n")
			discontinuity = segment.Discontinuity
		}
		_, _ = fmt.Fprintf(w, "#EXT-X-PROGRAM-DATE-TIME:%s\n", programDateTime(epochStart, segment.StartSample))
		_, _ = fmt.Fprintf(w, "#EXTINF:%.6f,\n", float64(segment.SampleCount)/44100)
		_, _ = fmt.Fprintf(w, "/radio/live/%s/aac/%d.aac?lease=%s\n", a.epoch, segment.Sequence, url.QueryEscape(lease))
	}
}

func (a *api) aacSegment(w http.ResponseWriter, r *http.Request) {
	identity, ok := a.mediaIdentity(w, r)
	if !ok {
		return
	}
	if r.PathValue("epoch") != a.epoch {
		http.Error(w, "epoch gone", http.StatusGone)
		return
	}
	if a.playout == nil {
		http.Error(w, "warming", http.StatusServiceUnavailable)
		return
	}
	lease := r.URL.Query().Get("lease")
	kind := hlsRequestKind(r, playout.HLSSegment)
	if !a.requireHLSRequest(w, identity, lease, kind) {
		return
	}
	raw := strings.TrimSuffix(r.PathValue("segment"), ".aac")
	sequence, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	segment, ok := a.playout.Segment(sequence)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "audio/aac")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Packed audio segments are finite. Native media clients may probe or
	// resume one with a byte range; there is no need for multipart ranges.
	if strings.Contains(r.Header.Get("Range"), ",") {
		http.Error(w, "multiple ranges are not supported", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodGet && kind == playout.HLSSegment {
		a.playout.ObserveHLSSegment(identity.Session.ID, lease)
	}
	http.ServeContent(w, r, "segment.aac", time.Time{}, bytes.NewReader(segment.Bytes))
}

func (a *api) playbackHandle(w http.ResponseWriter, r *http.Request) {
	identity, ok := a.mediaIdentity(w, r)
	if !ok {
		return
	}
	if a.playout == nil {
		http.Error(w, "warming", http.StatusServiceUnavailable)
		return
	}
	status, err := a.playout.MP3HandleStatus(identity.Session.ID, r.PathValue("handle"))
	if errors.Is(err, playout.ErrHandleGone) {
		http.Error(w, "gone", http.StatusGone)
		return
	}
	if errors.Is(err, playout.ErrHandleForbidden) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *api) mp3Stream(w http.ResponseWriter, r *http.Request) {
	identity, ok := a.mediaIdentity(w, r)
	if !ok {
		return
	}
	if r.PathValue("epoch") != a.epoch {
		http.Error(w, "epoch gone", http.StatusGone)
		return
	}
	if a.playout == nil {
		http.Error(w, "warming", http.StatusServiceUnavailable)
		return
	}
	stream, err := a.playout.OpenMP3(r.Context(), identity.Session.ID, r.PathValue("handle"))
	if errors.Is(err, playout.ErrHandleGone) {
		http.Error(w, "gone", http.StatusGone)
		return
	}
	if errors.Is(err, playout.ErrHandleForbidden) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if errors.Is(err, playout.ErrHandleBusy) {
		http.Error(w, "handle busy", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "warming", http.StatusServiceUnavailable)
		return
	}
	defer stream.Release()
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Accept-Ranges", "none")
	start := time.Now()
	// Prime the browser's progressive decoder from already available audio.
	// A tiny initial write can leave MP3 several seconds behind HLS while
	// the browser waits for enough bytes to start.
	const sampleRate = 44100
	available := a.playout.LiveSample() - stream.FirstFrameSample - sampleRate/4
	initial := max(int64(sampleRate/2), min(int64(8*sampleRate), available))
	controller := http.NewResponseController(w)
	first := stream.FirstFrameSample
	batch := make([]byte, 0, 8192)
	for {
		for i, frameStart := range stream.FrameStarts {
			if r.Context().Err() != nil {
				return
			}
			batch = append(batch, stream.Frame(i).Bytes...)
			if len(batch) < 4096 && i+1 < len(stream.FrameStarts) {
				continue
			}
			offset := frameStart - first - initial
			if wait := time.Until(start.Add(time.Duration(offset) * time.Second / sampleRate)); wait > 0 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(wait):
				}
			}
			_ = controller.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if _, err := w.Write(batch); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
			batch = batch[:0]
		}
		stream, err = a.playout.NextMP3(r.Context(), stream.EndSample)
		if err != nil {
			return
		}
	}
}

func (a *api) mediaIdentity(w http.ResponseWriter, r *http.Request) (*auth.Identity, bool) {
	cookie, err := r.Cookie(stationCookie(r))
	if err != nil || cookie.Value == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	identity, err := a.authenticate(r, cookie.Value)
	if err != nil {
		if errors.Is(err, auth.ErrUserBanned) {
			http.Error(w, "forbidden", http.StatusForbidden)
		} else {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
		return nil, false
	}
	return identity, true
}

func programDateTime(epochStartMS, sample int64) string {
	nanos := epochStartMS*int64(time.Millisecond) + sample*int64(time.Second)/44100
	return time.Unix(0, nanos).UTC().Format("2006-01-02T15:04:05.000000Z")
}

func hlsRequestKind(r *http.Request, media playout.HLSRequestKind) playout.HLSRequestKind {
	if r.URL.Query().Get("purpose") == "waveform" {
		return playout.HLSWaveform
	}
	return media
}

func (a *api) requireHLSRequest(w http.ResponseWriter, identity *auth.Identity, lease string, kind playout.HLSRequestKind) bool {
	if lease == "" {
		http.Error(w, "invalid lease", http.StatusForbidden)
		return false
	}
	if err := a.playout.HLSRequest(identity.Session.ID, lease, kind); err != nil {
		var limit *playout.LimitError
		if errors.As(err, &limit) {
			w.Header().Set("Retry-After", retryAfterSeconds(limit.RetryAfter))
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return false
		}
		http.Error(w, "invalid lease", http.StatusForbidden)
		return false
	}
	return true
}

func retryAfterSeconds(wait time.Duration) string {
	seconds := int((wait + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}
