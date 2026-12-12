package api

import (
	"strings"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

func TestPlaybackFormatsLegacyDefaults(t *testing.T) {
	formats := newPlaybackFormats(nil)
	cases := []struct {
		name   string
		source catalog.MediaSource
		want   bool
	}{
		{"mp3", catalog.MediaSource{Container: "mp3", Codec: "mp3", ContentType: "audio/mpeg"}, true},
		{"aac mp4", catalog.MediaSource{Container: "m4a", Codec: "aac", ContentType: "audio/mp4"}, true},
		{"aac adts", catalog.MediaSource{Container: "aac", Codec: "aac", ContentType: "audio/aac"}, true},
		{"alac", catalog.MediaSource{Container: "m4a", Codec: "alac", ContentType: "audio/mp4"}, false},
		{"flac", catalog.MediaSource{Container: "flac", Codec: "flac", ContentType: "audio/flac"}, false},
		{"vorbis", catalog.MediaSource{Container: "ogg", Codec: "vorbis", ContentType: "audio/ogg"}, false},
		{"pcm", catalog.MediaSource{Container: "wav", Codec: "pcm_s16le", ContentType: "audio/wav"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formats.allows(tc.source); got != tc.want {
				t.Fatalf("legacy allows = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlaybackFormatsTokenMappings(t *testing.T) {
	cases := []struct {
		token       string
		container   string
		codec       string
		contentType string
	}{
		{"mp3", "mp3", "mp3", "audio/mpeg"},
		{"aac-adts", "aac", "aac", "audio/aac"},
		{"aac-mp4", "m4a", "aac", "audio/mp4"},
		{"alac-mp4", "mp4", "alac", "audio/mp4"},
		{"flac", "flac", "flac", "audio/flac"},
		{"opus-ogg", "ogg", "opus", "audio/ogg"},
		{"vorbis-ogg", "oga", "vorbis", "audio/ogg"},
		{"opus-webm", "webm", "opus", "audio/webm"},
		{"pcm-wav", "wav", "pcm_s24le", "audio/wav"},
	}
	for _, tc := range cases {
		t.Run(tc.token, func(t *testing.T) {
			formats := newPlaybackFormats([]string{tc.token})
			source := catalog.MediaSource{Container: tc.container, Codec: tc.codec, ContentType: tc.contentType}
			if !formats.allows(source) {
				t.Fatalf("token %q rejected matching source", tc.token)
			}
			wrongType := source
			wrongType.ContentType = "application/octet-stream"
			if formats.allows(wrongType) {
				t.Fatalf("token %q accepted a non-audio content type", tc.token)
			}
			wrongCodec := source
			wrongCodec.Codec = "unsafe"
			if formats.allows(wrongCodec) {
				t.Fatalf("token %q accepted an unrelated codec", tc.token)
			}
		})
	}
}

func TestPlaybackFormatsEmptyAndUnknownAreClosed(t *testing.T) {
	mp3 := catalog.MediaSource{Container: "mp3", Codec: "mp3", ContentType: "audio/mpeg"}
	if newPlaybackFormats([]string{}).allows(mp3) {
		t.Fatal("empty capability list enabled a direct format")
	}
	if newPlaybackFormats([]string{"bogus"}).allows(mp3) {
		t.Fatal("unknown capability token enabled a direct format")
	}
	if !newPlaybackFormats([]string{"bogus", "mp3"}).allows(mp3) {
		t.Fatal("known token alongside an unknown token was rejected")
	}
}

func TestPlaybackFormatsContainerAliases(t *testing.T) {
	cases := []struct {
		token  string
		source catalog.MediaSource
	}{
		{"opus-ogg", catalog.MediaSource{Container: "opus", Codec: "opus", ContentType: "audio/opus"}},
		{"vorbis-ogg", catalog.MediaSource{Container: "vorbis", Codec: "vorbis", ContentType: "audio/ogg"}},
		{"pcm-wav", catalog.MediaSource{Container: "pcm", Codec: "pcm_s16le", ContentType: "audio/wav"}},
		{"aac-mp4", catalog.MediaSource{Container: "mov,mp4,m4a,3gp,3g2,mj2", Codec: "aac", ContentType: "audio/mp4"}},
		{"alac-mp4", catalog.MediaSource{Container: "m4a,m4b", Codec: "alac", ContentType: "audio/mp4"}},
		{"aac-adts", catalog.MediaSource{Container: "aac,adts", Codec: "aac", ContentType: "audio/aac"}},
		{"opus-ogg", catalog.MediaSource{Container: "ogg,opus", Codec: "opus", ContentType: "audio/ogg"}},
		{"vorbis-ogg", catalog.MediaSource{Container: "ogg,vorbis", Codec: "vorbis", ContentType: "audio/ogg"}},
	}
	for _, tc := range cases {
		if !newPlaybackFormats([]string{tc.token}).allows(tc.source) {
			t.Fatalf("%s rejected container alias %+v", tc.token, tc.source)
		}
	}

	legacy := newPlaybackFormats(nil)
	realM4A := catalog.MediaSource{
		Container: "mov,mp4,m4a,3gp,3g2,mj2", Codec: "aac", ContentType: "audio/mp4",
	}
	if !legacy.allows(realM4A) {
		t.Fatal("legacy defaults rejected a comma-delimited AAC/MP4 container")
	}
	realALAC := realM4A
	realALAC.Codec = "alac"
	if legacy.allows(realALAC) {
		t.Fatal("legacy defaults accepted ALAC")
	}
}

func TestPlaybackFormatsDirectProfiles(t *testing.T) {
	if got := newPlaybackFormats(nil).directPlayFormats(); got != nil {
		t.Fatalf("legacy profiles = %+v, want nil", got)
	}
	if got := newPlaybackFormats([]string{}).directPlayFormats(); got == nil || len(got) != 0 {
		t.Fatalf("empty profiles = %+v, want non-nil empty", got)
	}
	flac := newPlaybackFormats([]string{"flac"}).directPlayFormats()
	if len(flac) != 1 || flac[0].Container != "flac" || flac[0].Codec != "flac" {
		t.Fatalf("flac profiles = %+v", flac)
	}
	pcm := newPlaybackFormats([]string{"pcm-wav"}).directPlayFormats()
	if len(pcm) < 1 {
		t.Fatalf("pcm profiles = %+v", pcm)
	}
	for _, profile := range pcm {
		if (profile.Container != "wav" && profile.Container != "wave") || !strings.HasPrefix(profile.Codec, "pcm") {
			t.Fatalf("pcm profile = %+v", profile)
		}
	}
}

func TestEffectiveProgressivePosition(t *testing.T) {
	cases := []struct {
		duration int64
		position int64
		want     int64
	}{
		{205000, 204000, 200000},
		{205000, 120000, 120000},
		{3000, 2500, 0},
		{0, 2500, 2500},
		{10000, 9000, 5000},
		{0, 0, 0},
	}
	for _, tc := range cases {
		if got := effectiveProgressivePosition(tc.duration, tc.position); got != tc.want {
			t.Fatalf("effectiveProgressivePosition(%d, %d) = %d, want %d",
				tc.duration, tc.position, got, tc.want)
		}
	}
}
