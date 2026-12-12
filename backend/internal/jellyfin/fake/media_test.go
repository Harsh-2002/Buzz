package fake

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestSyntheticAudioIsSilentMP3Frames(t *testing.T) {
	seed := testSeed()
	track := &seed.Tracks[0]
	data := syntheticAudio(track)
	if len(data) == 0 || len(data)%mp3FrameBytes != 0 {
		t.Fatalf("MP3 length = %d, not a whole number of %d-byte frames", len(data), mp3FrameBytes)
	}
	for offset := 0; offset < len(data); offset += mp3FrameBytes {
		if !bytes.Equal(data[offset:offset+4], mp3FrameHeader[:]) {
			t.Fatalf("frame at %d has header %x", offset, data[offset:offset+4])
		}
	}
	frames := len(data) / mp3FrameBytes
	want := int(math.Round(float64(track.DurationMs) * mp3SampleRate / (1000 * mp3SamplesPerFrame)))
	if frames != want {
		t.Fatalf("frames = %d, want %d", frames, want)
	}
	if got, wantTag := syntheticETag(track), syntheticETag(track); got != wantTag || got == "" {
		t.Fatalf("ETag = %q / %q", got, wantTag)
	}
	// The unsupported ALAC source remains opaque; it is rejected before any
	// stream is requested by the app.
	unsupported := seed.Tracks[3]
	if got := len(syntheticAudio(&unsupported)); got != 64<<10 {
		t.Fatalf("unsupported codec length = %d, want opaque fallback", got)
	}
}

func TestFavoritesWriteThroughAndIsolation(t *testing.T) {
	f := newFixture(t)
	user1, _ := f.login(t, "Test One", "fixture-usr-1")
	user2, _ := f.login(t, "Test Two", "fixture-usr-2")

	resp, data := do(t, http.MethodPost, f.server.URL+"/UserFavoriteItems/jf-track-b1?userId=jf-user-1", user1, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("favorite POST status = %d: %s", resp.StatusCode, string(data))
	}
	if !decode[userItemData](t, data).IsFavorite {
		t.Fatal("favorite POST returned false")
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&filters=IsFavorite", user1, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("liked query status = %d", resp.StatusCode)
	}
	liked := decode[itemsResult](t, data)
	if liked.TotalRecordCount != 2 {
		t.Fatalf("user 1 favorites = %d, want 2", liked.TotalRecordCount)
	}

	// User 2's favorite state is independent.
	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&filters=IsFavorite", user2, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user 2 liked query status = %d", resp.StatusCode)
	}
	if got := decode[itemsResult](t, data); got.TotalRecordCount != 1 || got.Items[0].ID != "jf-track-b1" {
		t.Fatalf("user 2 favorites = %+v", got)
	}

	resp, data = do(t, http.MethodDelete, f.server.URL+"/UserFavoriteItems/jf-track-b1?userId=jf-user-1", user1, nil)
	if resp.StatusCode != http.StatusOK || decode[userItemData](t, data).IsFavorite {
		t.Fatalf("favorite DELETE = %d %s", resp.StatusCode, string(data))
	}

	resp, _ = do(t, http.MethodPost, f.server.URL+"/UserFavoriteItems/jf-track-h1?userId=jf-user-2", user2, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden favorite status = %d, want 403", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodPost, f.server.URL+"/UserFavoriteItems/jf-track-a1?userId=jf-user-1", user2, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign user query status = %d, want 403", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodPost, f.server.URL+"/UserFavoriteItems/jf-does-not-exist", user1, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown favorite status = %d, want 404", resp.StatusCode)
	}
}

func TestPlaybackInfoAndRange(t *testing.T) {
	f := newFixture(t)
	token, _ := f.login(t, "Test One", "fixture-usr-1")

	resp, data := do(t, http.MethodPost, f.server.URL+"/Items/jf-track-a1/PlaybackInfo?userId=jf-user-1", token, []byte(`{}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("playback info status = %d: %s", resp.StatusCode, string(data))
	}
	var info struct {
		MediaSources []mediaSource `json:"MediaSources"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		t.Fatal(err)
	}
	if len(info.MediaSources) != 1 {
		t.Fatalf("media sources = %d", len(info.MediaSources))
	}
	source := info.MediaSources[0]
	if source.ID != "jf-source-a1" || !source.SupportsDirectPlay {
		t.Fatalf("unexpected direct source: %+v", source)
	}

	resp, data = do(t, http.MethodPost, f.server.URL+"/Items/jf-track-b2/PlaybackInfo", token, []byte(`{}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unsupported playback info status = %d", resp.StatusCode)
	}
	if err := json.Unmarshal(data, &info); err != nil {
		t.Fatal(err)
	}
	if len(info.MediaSources) != 1 || info.MediaSources[0].SupportsDirectPlay {
		t.Fatalf("unsupported source = %+v", info.MediaSources)
	}
	if !strings.Contains(info.MediaSources[0].TranscodingURL, "ApiKey=") {
		t.Fatalf("transcoding URL does not expose the token-bearing seam: %q", info.MediaSources[0].TranscodingURL)
	}

	track := &f.seed.Tracks[0]
	wantSize := len(f.handler.audioBytesFor(track).Data)
	streamURL := f.server.URL + "/Audio/jf-track-a1/stream?static=true&mediaSourceId=jf-source-a1&userId=jf-user-1"
	req, _ := http.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Authorization", clientHeader(token))
	req.Header.Set("Range", "bytes=0-99")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 100)
	n, _ := io.ReadFull(resp.Body, body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || n != 100 {
		t.Fatalf("range status=%d bytes=%d, want 206/100", resp.StatusCode, n)
	}
	if got := resp.Header.Get("Content-Range"); got != "bytes 0-99/"+strconv.Itoa(wantSize) {
		t.Fatalf("Content-Range = %q, want total %d", got, wantSize)
	}
	if got := resp.Header.Get("Content-Length"); got != "100" {
		t.Fatalf("Content-Length = %q", got)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	if source.ETag != etag {
		t.Fatalf("PlaybackInfo ETag %q != stream ETag %q", source.ETag, etag)
	}

	// HEAD mirrors the status and headers without a body.
	req, _ = http.NewRequest(http.MethodHead, streamURL, nil)
	req.Header.Set("Authorization", clientHeader(token))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200 without Range", resp.StatusCode)
	}
	if resp.Header.Get("Content-Length") != strconv.Itoa(wantSize) {
		t.Fatalf("HEAD length = %q, want %d", resp.Header.Get("Content-Length"), wantSize)
	}

	// If-Range mismatch falls back to a full 200.
	req, _ = http.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Authorization", clientHeader(token))
	req.Header.Set("Range", "bytes=0-9")
	req.Header.Set("If-Range", `"stale"`)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("If-Range mismatch status = %d, want 200", resp.StatusCode)
	}

	// Unsatisfiable range is a bodyless 416.
	req, _ = http.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Authorization", clientHeader(token))
	req.Header.Set("Range", "bytes=999999-")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data = make([]byte, 1)
	n, _ = resp.Body.Read(data)
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable || n != 0 {
		t.Fatalf("bad range status=%d body=%d, want 416/0", resp.StatusCode, n)
	}
	if got := resp.Header.Get("Content-Range"); got != "bytes */"+strconv.Itoa(wantSize) {
		t.Fatalf("416 Content-Range = %q, want total %d", got, wantSize)
	}

	// The direct stream refuses a non-static request.
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Audio/jf-track-a1/stream?static=false", token, nil)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("static=false status = %d, want 415", resp.StatusCode)
	}
	// A universal request with no explicit profile uses Jellyfin's default MP3
	// transcode. The fake advertises transcoding, so it must deliver it.
	resp, body = do(t, http.MethodGet, f.server.URL+"/Audio/jf-track-b2/universal", token, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "audio/mpeg" ||
		len(body) < 4 || body[0] != 0xFF || body[1] != 0xFB {
		t.Fatalf("default universal status=%d type=%q body=%x", resp.StatusCode, resp.Header.Get("Content-Type"), body[:min(4, len(body))])
	}

	// The same source does deliver a real MP3 progressive transcode when the
	// client asks for one. This is the rendition the app caches and seeks.
	transcodeURL := f.server.URL + "/Audio/jf-track-b2/universal?mediaSourceId=jf-source-b2&userId=jf-user-1" +
		"&audioCodec=mp3&transcodingContainer=mp3&maxStreamingBitrate=160000&maxAudioChannels=2"
	resp, body = do(t, http.MethodGet, transcodeURL, token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("transcode status = %d: %s", resp.StatusCode, string(body))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "audio/mpeg" {
		t.Fatalf("transcode content type = %q", ct)
	}
	if ranges := resp.Header.Get("Accept-Ranges"); ranges != "none" {
		t.Fatalf("transcode Accept-Ranges = %q, want none", ranges)
	}
	if len(body) < 4 || body[0] != 0xFF || body[1] != 0xFB {
		t.Fatalf("transcode is not MPEG audio: %x", body[:min(4, len(body))])
	}
	// Jellyfin streams a progressive transcode, so the fixture does not
	// promise a Content-Length the app could mistake for a static file.
	if got := resp.Header.Get("Content-Length"); got != "" && got != strconv.Itoa(len(body)) {
		t.Fatalf("transcode Content-Length = %q, body = %d", got, len(body))
	}

	// With no working encoder, the policy stops advertising transcoding and
	// the same request fails honestly.
	f.handler.SetTranscodingEnabled(false)
	resp, body = do(t, http.MethodPost, f.server.URL+"/Items/jf-track-b2/PlaybackInfo", token, []byte(`{}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disabled playback info status = %d", resp.StatusCode)
	}
	info.MediaSources = nil
	if err := json.Unmarshal(body, &info); err != nil {
		t.Fatal(err)
	}
	if len(info.MediaSources) != 1 || info.MediaSources[0].SupportsTranscoding ||
		info.MediaSources[0].TranscodingURL != "" {
		t.Fatalf("disabled transcode policy = %+v", info.MediaSources)
	}
	resp, _ = do(t, http.MethodGet, transcodeURL, token, nil)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("disabled transcode status = %d, want 415", resp.StatusCode)
	}
}

func TestPlaybackReports(t *testing.T) {
	f := newFixture(t)
	token, _ := f.login(t, "Test One", "fixture-usr-1")
	body, _ := json.Marshal(map[string]any{
		"ItemId":        "jf-track-a1",
		"MediaSourceId": "jf-source-a1",
		"PlaySessionId": "ps-test",
		"PositionTicks": 10000000,
		"PlayMethod":    "DirectPlay",
	})
	resp, _ := do(t, http.MethodPost, f.server.URL+"/Sessions/Playing", token, body)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("playing status = %d, want 204", resp.StatusCode)
	}
	reports := f.handler.Reports()
	if len(reports) != 1 || reports[0].ItemID != "jf-track-a1" || reports[0].Kind != "start" {
		t.Fatalf("reports = %+v", reports)
	}

	resp, _ = do(t, http.MethodPost, f.server.URL+"/Sessions/Playing/Stopped", token, []byte(`{"ItemId":"jf-track-does-not-exist"}`))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown report item status = %d, want 404", resp.StatusCode)
	}
}
