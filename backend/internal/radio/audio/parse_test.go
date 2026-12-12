package audio

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func adtsFrame(profile, sampleRateIndex, channels, payload int, crc bool) []byte {
	headerLen := 7
	protection := 1
	if crc {
		headerLen = 9
		protection = 0
	}
	frameLen := headerLen + payload
	frame := make([]byte, frameLen)
	frame[0] = 0xFF
	frame[1] = 0xF0 | byte(protection)
	frame[2] = byte(profile<<6) | byte(sampleRateIndex<<2) | byte((channels>>2)&1)
	frame[3] = byte((channels&3)<<6) | byte((frameLen>>11)&3)
	frame[4] = byte((frameLen >> 3) & 0xFF)
	frame[5] = byte((frameLen&7)<<5) | 0x1F
	frame[6] = 0xFC
	for i := headerLen; i < frameLen; i++ {
		frame[i] = byte(i)
	}
	return frame
}

func adtsStream(frames int, crc bool) []byte {
	out := make([]byte, 0, frames*32)
	for i := 0; i < frames; i++ {
		out = append(out, adtsFrame(1, 4, 2, 16, crc)...)
	}
	return out
}

func TestParseAACAndSegmentTimestamps(t *testing.T) {
	stream, err := ParseAAC(adtsStream(180, false), Limits{})
	if err != nil {
		t.Fatalf("ParseAAC: %v", err)
	}
	if stream.Info.SampleCount != 180*1024 || stream.Info.SampleRate != 44100 || stream.Info.Channels != 2 {
		t.Errorf("info = %+v", stream.Info)
	}
	if len(stream.Frames) != 180 {
		t.Fatalf("frames = %d", len(stream.Frames))
	}
	segments, err := SegmentAAC(stream, 44100)
	if err != nil {
		t.Fatalf("SegmentAAC: %v", err)
	}
	if len(segments) != 2 {
		t.Fatalf("segments = %d", len(segments))
	}
	for i, segment := range segments {
		if segment.SampleCount != SegmentSamples {
			t.Errorf("segment %d samples = %d", i, segment.SampleCount)
		}
		wantStart := int64(44100 + i*SegmentSamples)
		if segment.StartSample != wantStart {
			t.Errorf("segment %d start = %d, want %d", i, segment.StartSample, wantStart)
		}
		if !strings.HasPrefix(string(segment.Bytes), "ID3") {
			t.Fatalf("segment %d has no ID3 tag", i)
		}
		owner, timestamp := parseTimestampTag(t, segment.Bytes)
		if owner != "com.apple.streaming.transportStreamTimestamp" {
			t.Errorf("owner = %q", owner)
		}
		want := uint64(wantStart * 90000 / 44100)
		if timestamp != want {
			t.Errorf("timestamp = %d, want %d", timestamp, want)
		}
		if timestamp>>33 != 0 {
			t.Errorf("timestamp upper bits set: %x", timestamp)
		}
	}
}

func TestAACSegmentingPreservesFinalFrames(t *testing.T) {
	for _, count := range []int{1, 37, 90, 91, 125, 126, 179, 181} {
		source := adtsStream(count, false)
		stream, err := ParseAAC(source, Limits{})
		if err != nil {
			t.Fatal(err)
		}
		segments, err := SegmentAAC(stream, 0)
		if err != nil {
			t.Fatal(err)
		}
		var reconstructed []byte
		var cursor int64
		for _, segment := range segments {
			if segment.StartSample != cursor || segment.SampleCount > SegmentSamples {
				t.Fatalf("%d frames: incorrect segment layout", count)
			}
			data, err := unpackSegment(segment)
			if err != nil {
				t.Fatal(err)
			}
			reconstructed = append(reconstructed, data...)
			cursor += int64(segment.SampleCount)
		}
		if cursor != int64(count*AACFrameSamples) || !bytes.Equal(source, reconstructed) {
			t.Fatalf("%d frames: the packed stream lost or duplicated audio", count)
		}
	}
}

func parseTimestampTag(t *testing.T, segment []byte) (string, uint64) {
	t.Helper()
	if len(segment) < 10 || string(segment[:3]) != "ID3" {
		t.Fatal("missing ID3 header")
	}
	tagSize, err := decodeSyncSafe(segment[6:10])
	if err != nil {
		t.Fatal(err)
	}
	if 10+tagSize > len(segment) {
		t.Fatal("ID3 tag size exceeds segment")
	}
	body := segment[10 : 10+tagSize]
	if len(body) < 10+4 {
		t.Fatal("short PRIV frame")
	}
	if string(body[:4]) != "PRIV" {
		t.Fatalf("frame = %q", body[:4])
	}
	frameSize, err := decodeSyncSafe(body[4:8])
	if err != nil {
		t.Fatal(err)
	}
	payload := body[10 : 10+frameSize]
	owner, data, ok := strings.Cut(string(payload), "\x00")
	if !ok || len(data) != 8 {
		t.Fatalf("payload = %x", payload)
	}
	return owner, binary.BigEndian.Uint64([]byte(data))
}

func TestParseAACCRCAndErrors(t *testing.T) {
	stream, err := ParseAAC(adtsStream(3, true), Limits{})
	if err != nil {
		t.Fatalf("CRC stream: %v", err)
	}
	if len(stream.Frames) != 3 {
		t.Errorf("CRC frames = %d", len(stream.Frames))
	}
	if _, err := ParseAAC(adtsStream(3, false)[:10], Limits{}); err == nil {
		t.Error("truncated stream accepted")
	}
	cases := map[string][]byte{
		"wrong profile":     adtsFrame(2, 4, 2, 8, false),
		"wrong sample rate": adtsFrame(1, 3, 2, 8, false),
		"mono":              adtsFrame(1, 4, 1, 8, false),
	}
	for name, frame := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseAAC(frame, Limits{}); err == nil {
				t.Fatal("invalid frame accepted")
			}
		})
	}
}

func mp3Frame(marker string, channels, sampleRateIndex, version, layer, bitrateIndex int) []byte {
	frameLen := 144 * mpeg1Layer3Bitrates[bitrateIndex] * 1000 / 44100
	if frameLen < 4 {
		frameLen = 4
	}
	frame := make([]byte, frameLen)
	frame[0] = 0xFF
	frame[1] = 0xE0 | byte(version<<3) | byte(layer<<1) | 1
	frame[2] = byte(bitrateIndex<<4) | byte(sampleRateIndex<<2)
	frame[3] = byte(channels << 6)
	// Side info begins at byte 4 for stereo MPEG-1; set a nonzero main_data_begin.
	if frameLen > 6 {
		frame[4] = 0x02
		frame[5] = 0x80
	}
	if marker != "" && frameLen > 40 {
		copy(frame[36:40], marker)
	}
	for i := 36; i < len(frame); i++ {
		if frame[i] == 0 {
			frame[i] = byte(i)
		}
	}
	return frame
}

func mp3Stream(frames int) []byte {
	out := make([]byte, 0, frames*417)
	for i := 0; i < frames; i++ {
		out = append(out, mp3Frame("", 0, 0, 3, 1, 9)...)
	}
	return out
}

func TestParseMP3TagsAndFrames(t *testing.T) {
	tagBody := []byte("tag-body!")
	tag := make([]byte, 10)
	copy(tag, "ID3")
	tag[3] = 4
	putSyncSafe(tag[6:10], len(tagBody))
	body := append(tag, tagBody...)
	id3v1 := make([]byte, 128)
	copy(id3v1, "TAG")
	streamBytes := append(body, mp3Stream(10)...)
	streamBytes = append(streamBytes, id3v1...)

	stream, err := ParseMP3(streamBytes, Limits{})
	if err != nil {
		t.Fatalf("ParseMP3: %v", err)
	}
	if len(stream.Frames) != 10 || stream.Info.SampleCount != 10*1152 {
		t.Errorf("stream = %+v frames=%d", stream.Info, len(stream.Frames))
	}
	if stream.Frames[0].MainDataBegin == 0 {
		t.Error("main_data_begin was not indexed")
	}

	xing := mp3Frame("Xing", 0, 0, 3, 1, 9)
	xingStream := append(xing, mp3Stream(3)...)
	parsed, err := ParseMP3(xingStream, Limits{})
	if err != nil {
		t.Fatalf("Xing stream: %v", err)
	}
	if len(parsed.Frames) != 3 {
		t.Errorf("Xing frames = %d, want 3", len(parsed.Frames))
	}
}

func TestParseMP3Errors(t *testing.T) {
	cases := map[string][]byte{
		"truncated":         mp3Stream(2)[:100],
		"wrong sample rate": mp3Frame("", 0, 1, 3, 1, 9),
		"mono":              mp3Frame("", 3, 0, 3, 1, 9),
		"mpeg2":             mp3Frame("", 0, 0, 2, 1, 9),
		"layer II":          mp3Frame("", 0, 0, 3, 2, 9),
		"free bitrate":      mp3Frame("", 0, 0, 3, 1, 0),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseMP3(data, Limits{}); err == nil {
				t.Fatal("invalid stream accepted")
			}
		})
	}
}
