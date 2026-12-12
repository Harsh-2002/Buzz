package jellyfin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPlaybackInfoDirectPlayProfiles(t *testing.T) {
	type requestProfile struct {
		Container  string `json:"Container"`
		Type       string `json:"Type"`
		AudioCodec string `json:"AudioCodec"`
	}
	type requestBody struct {
		DeviceProfile struct {
			MaxStreamingBitrate int              `json:"MaxStreamingBitrate"`
			DirectPlayProfiles  []requestProfile `json:"DirectPlayProfiles"`
			TranscodingProfiles []requestProfile `json:"TranscodingProfiles"`
		} `json:"DeviceProfile"`
	}
	call := func(t *testing.T, formats []DirectPlayFormat) requestBody {
		t.Helper()
		var captured requestBody
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/Items/jf-track-test/PlaybackInfo" {
				t.Fatalf("path = %q", r.URL.Path)
			}
			if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
				t.Fatalf("decode profile: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"MediaSources":[],"PlaySessionId":"ps-test"}`))
		}))
		defer server.Close()
		client, err := New(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.PlaybackInfo(context.Background(), "token", "device", "user", "jf-track-test", formats); err != nil {
			t.Fatalf("PlaybackInfo: %v", err)
		}
		return captured
	}

	legacy := call(t, nil)
	if legacy.DeviceProfile.MaxStreamingBitrate != 320000 {
		t.Fatalf("legacy max bitrate = %d", legacy.DeviceProfile.MaxStreamingBitrate)
	}
	if len(legacy.DeviceProfile.DirectPlayProfiles) != 3 {
		t.Fatalf("legacy direct profiles = %+v", legacy.DeviceProfile.DirectPlayProfiles)
	}
	if len(legacy.DeviceProfile.TranscodingProfiles) != 1 ||
		legacy.DeviceProfile.TranscodingProfiles[0].AudioCodec != "mp3" {
		t.Fatalf("legacy transcoding profiles = %+v", legacy.DeviceProfile.TranscodingProfiles)
	}

	explicit := call(t, []DirectPlayFormat{{Container: "flac", Codec: "flac"}})
	if explicit.DeviceProfile.MaxStreamingBitrate != 100_000_000 {
		t.Fatalf("explicit max bitrate = %d", explicit.DeviceProfile.MaxStreamingBitrate)
	}
	if len(explicit.DeviceProfile.DirectPlayProfiles) != 1 {
		t.Fatalf("explicit direct profiles = %+v", explicit.DeviceProfile.DirectPlayProfiles)
	}
	profile := explicit.DeviceProfile.DirectPlayProfiles[0]
	if profile.Container != "flac" || profile.AudioCodec != "flac" || profile.Type != "Audio" {
		t.Fatalf("explicit profile = %+v", profile)
	}
}
