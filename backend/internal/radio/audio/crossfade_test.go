package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestFFmpegCrossfade(t *testing.T) {
	path := os.Getenv("RADIO_TEST_FFMPEG")
	if path == "" {
		t.Skip("set RADIO_TEST_FFMPEG to an absolute FFmpeg executable")
	}
	mixer, err := NewCrossfader(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tone := func(frequency, frames int, start int64) Segment {
		t.Helper()
		args := []string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i",
			fmt.Sprintf("sine=frequency=%d:sample_rate=%d", frequency, StationSampleRate),
			"-ac", "2", "-c:a", "aac", "-frames:a", fmt.Sprint(frames + 1), "-f", "adts", "pipe:1"}
		data, err := exec.CommandContext(ctx, path, args...).Output()
		if err != nil {
			t.Fatal(err)
		}
		stream, err := ParseAAC(data, Limits{MaxBytes: maxMixBytes})
		if err != nil {
			t.Fatal(err)
		}
		if len(stream.Frames) < frames+1 {
			t.Fatal("tone encoder did not produce enough frames")
		}
		stream.Frames = stream.Frames[1 : frames+1]
		segments, err := SegmentAAC(stream, start)
		if err != nil {
			t.Fatal(err)
		}
		return segments[0]
	}
	outgoing := tone(440, 63, SegmentSamples)
	incoming := tone(880, SegmentFrames, outgoing.StartSample+int64(outgoing.SampleCount))
	mixed, err := mixer.Mix(ctx, outgoing, incoming)
	if err != nil {
		t.Fatal(err)
	}
	if mixed.StartSample != outgoing.StartSample || mixed.SampleCount != outgoing.SampleCount {
		t.Fatalf("mixed segment timing: start %d, samples %d", mixed.StartSample, mixed.SampleCount)
	}
	payload, err := unpackSegment(mixed)
	if err != nil {
		t.Fatal(err)
	}
	mp3, err := mixer.EncodeMP3(ctx, []Segment{mixed})
	if err != nil {
		t.Fatal(err)
	}
	var mp3Payload []byte
	for _, frame := range mp3 {
		mp3Payload = append(mp3Payload, frame.Bytes...)
	}
	for _, fixture := range []struct {
		format string
		data   []byte
	}{{"aac", payload}, {"mp3", mp3Payload}} {
		decode := exec.CommandContext(ctx, path, "-hide_banner", "-loglevel", "error", "-f", fixture.format, "-i", "pipe:0",
			"-ac", "1", "-f", "s16le", "pipe:1")
		decode.Stdin = bytes.NewReader(fixture.data)
		pcm, err := decode.Output()
		if err != nil {
			t.Fatal(err)
		}
		want := outgoing.SampleCount
		if fixture.format == "mp3" {
			want = want / MP3FrameSamples * MP3FrameSamples
		}
		if len(pcm)/2 != want {
			t.Fatalf("%s decoded %d samples, want %d", fixture.format, len(pcm)/2, want)
		}
		strength := func(frequency, offset int) float64 {
			var cosine, sine float64
			for i := range 4410 {
				value := float64(int16(binary.LittleEndian.Uint16(pcm[(offset+i)*2:])))
				phase := 2 * math.Pi * float64(frequency*i) / StationSampleRate
				cosine += value * math.Cos(phase)
				sine += value * math.Sin(phase)
			}
			return math.Hypot(cosine, sine)
		}
		early := 4410
		middle := outgoing.SampleCount - CrossfadeSamples/2 - 2205
		late := outgoing.SampleCount - 6600
		if strength(440, early) < 4*strength(880, early) ||
			strength(880, late) < 4*strength(440, late) {
			t.Fatalf("%s: the outgoing and incoming tones do not dominate their respective ends", fixture.format)
		}
		if strength(440, middle) < 0.3*strength(440, early) ||
			strength(880, middle) < 0.3*strength(880, late) {
			t.Fatalf("%s: the two tones do not overlap in the middle", fixture.format)
		}
	}
}
