package catalog

import "testing"

func TestContentTypeHandlesContainerLists(t *testing.T) {
	cases := []struct {
		container string
		codec     string
		want      string
	}{
		{"mov,mp4,m4a,3gp,3g2,mj2", "aac", "audio/mp4"},
		{"mov,mp4,m4a,3gp,3g2,mj2", "alac", "audio/mp4"},
		{"m4a,m4b", "alac", "audio/mp4"},
		{"aac,adts", "aac", "audio/aac"},
		{"ogg,opus", "opus", "audio/ogg"},
		{"ogg,vorbis", "vorbis", "audio/ogg"},
		{"webm", "opus", "audio/webm"},
		{"wav", "pcm_s16le", "audio/wav"},
		{"", "aac", "audio/mp4"},
		{"", "pcm_s24le", "audio/wav"},
	}
	for _, tc := range cases {
		if got := ContentType(tc.container, tc.codec); got != tc.want {
			t.Fatalf("ContentType(%q, %q) = %q, want %q", tc.container, tc.codec, got, tc.want)
		}
	}
}

func TestDirectPlayableHandlesContainerLists(t *testing.T) {
	mp4Family := MediaSource{
		Container:   "mov,mp4,m4a,3gp,3g2,mj2",
		Codec:       "aac",
		ContentType: "audio/mp4",
	}
	if !DirectPlayable(mp4Family) {
		t.Fatal("AAC in the real MP4 container list was rejected")
	}
	mp4Family.Codec = "alac"
	if DirectPlayable(mp4Family) {
		t.Fatal("ALAC was accepted by the legacy allowlist")
	}
	adts := MediaSource{Container: "aac,adts", Codec: "aac", ContentType: "audio/aac"}
	if !DirectPlayable(adts) {
		t.Fatal("ADTS AAC was rejected")
	}
	m4b := MediaSource{Container: "m4a,m4b", Codec: "aac", ContentType: "audio/mp4"}
	if !DirectPlayable(m4b) {
		t.Fatal("M4B/AAC was rejected")
	}
}
