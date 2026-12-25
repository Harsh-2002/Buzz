package audio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

const (
	maxMixBytes = 1 << 20
	maxMP3Bytes = MaxRenditionBytes
	// CrossfadeFrames is about 0.84 s and an exact multiple of both codec frame grids.
	CrossfadeFrames  = 36
	CrossfadeSamples = CrossfadeFrames * AACFrameSamples
)

// Crossfader mixes one pair of packed AAC segments into one station segment.
// The executable is configured by the operator; arguments and inputs cannot
// select a command, a protocol, or a path outside this job's private directory.
type Crossfader struct {
	executable string
}

func NewCrossfader(path string) (*Crossfader, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("audio: crossfade executable must be an absolute path")
	}
	if _, err := exec.LookPath(path); err != nil {
		return nil, fmt.Errorf("audio: crossfade executable: %w", err)
	}
	return &Crossfader{executable: path}, nil
}

func (m *Crossfader) Mix(ctx context.Context, outgoing, incoming Segment) (Segment, error) {
	if outgoing.SampleCount < CrossfadeSamples || incoming.SampleCount < CrossfadeSamples ||
		outgoing.SampleCount%AACFrameSamples != 0 {
		return Segment{}, errors.New("audio: not enough audio to crossfade")
	}
	dir, err := os.MkdirTemp("", "radio-crossfade-")
	if err != nil {
		return Segment{}, err
	}
	defer os.RemoveAll(dir)

	for i, segment := range []Segment{outgoing, incoming} {
		payload, err := unpackSegment(segment)
		if err != nil {
			return Segment{}, err
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.aac", i)), payload, 0o600); err != nil {
			return Segment{}, err
		}
	}

	cmd := exec.CommandContext(ctx, m.executable,
		"-nostdin", "-hide_banner", "-loglevel", "error", "-filter_complex_threads", "1",
		"-protocol_whitelist", "file", "-threads", "1", "-f", "aac", "-i", "0.aac",
		"-protocol_whitelist", "file", "-threads", "1", "-f", "aac", "-i", "1.aac",
		"-filter_complex", fmt.Sprintf("[1:a]atrim=end_sample=%d[head];[0:a][head]acrossfade=ns=%d:c1=tri:c2=tri[mix]", CrossfadeSamples, CrossfadeSamples),
		"-map", "[mix]", "-c:a", "aac", "-profile:a", "aac_low", "-ar", "44100", "-ac", "2",
		"-threads", "1", "-b:a", "160k", "-frames:a", fmt.Sprint(outgoing.SampleCount/AACFrameSamples+1), "-f", "adts", "pipe:1")
	cmd.Dir = dir
	cmd.Env = []string{"LC_ALL=C"}
	out := mixOutput{limit: maxMixBytes}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return Segment{}, fmt.Errorf("audio: crossfade encoder: %w", err)
	}
	stream, err := ParseAAC(out.buffer.Bytes(), Limits{MaxBytes: maxMixBytes})
	if err != nil {
		return Segment{}, err
	}
	// The FFmpeg AAC encoder emits one priming frame. Drop it so the mixed
	// boundary occupies exactly one station segment.
	if len(stream.Frames) != outgoing.SampleCount/AACFrameSamples+1 {
		return Segment{}, fmt.Errorf("audio: crossfade returned %d frames", len(stream.Frames))
	}
	stream.Frames = stream.Frames[1:]
	packed, err := SegmentAAC(stream, outgoing.StartSample)
	if err != nil {
		return Segment{}, err
	}
	return packed[0], nil
}

// EncodeMP3 produces a station rendition whose frames can be spliced on the
// codec grid: no frame refers back to the previous frame's bit reservoir.
func (m *Crossfader) EncodeMP3(ctx context.Context, segments []Segment) ([]Frame, error) {
	inputs := make([]io.Reader, 0, len(segments))
	var samples int
	for _, segment := range segments {
		payload, err := unpackSegment(segment)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, bytes.NewReader(payload))
		samples += segment.SampleCount
	}
	count := samples / MP3FrameSamples
	if count == 0 {
		return nil, errors.New("audio: no complete MP3 frames")
	}
	cmd := exec.CommandContext(ctx, m.executable,
		"-nostdin", "-hide_banner", "-loglevel", "error", "-protocol_whitelist", "pipe",
		"-threads", "1", "-f", "aac", "-i", "pipe:0",
		"-map", "0:a:0", "-c:a", "libmp3lame", "-reservoir", "0", "-ar", "44100", "-ac", "2",
		"-threads", "1", "-b:a", "160k", "-frames:a", fmt.Sprint(count+1),
		"-write_xing", "0", "-id3v2_version", "0", "-f", "mp3", "pipe:1")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Stdin = io.MultiReader(inputs...)
	out := mixOutput{limit: maxMP3Bytes}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("audio: MP3 encoding failed: %w", err)
	}
	stream, err := ParseMP3(out.buffer.Bytes(), Limits{MaxBytes: maxMP3Bytes})
	if err != nil {
		return nil, err
	}
	if len(stream.Frames) < count+1 || len(stream.Frames) > count+2 {
		return nil, fmt.Errorf("audio: MP3 encoder returned %d frames, expected %d plus encoder delay and padding", len(stream.Frames), count)
	}
	// LAME and its decoder introduce approximately one frame of delay.
	// Discard it consistently for complete renditions and replacement tails.
	frames := stream.Frames[1 : count+1]
	for _, frame := range frames {
		if frame.MainDataBegin != 0 {
			return nil, errors.New("audio: MP3 encoder produced a dependent frame")
		}
	}
	return frames, nil
}

// TrimAACHead removes frames that already played as part of a crossfade.
func TrimAACHead(segment Segment, samples int) (Segment, error) {
	if samples <= 0 || samples >= segment.SampleCount || samples%AACFrameSamples != 0 {
		return Segment{}, errors.New("audio: invalid AAC head trim")
	}
	payload, err := unpackSegment(segment)
	if err != nil {
		return Segment{}, err
	}
	stream, err := ParseAAC(payload, Limits{})
	if err != nil {
		return Segment{}, err
	}
	if len(stream.Frames)*AACFrameSamples != segment.SampleCount {
		return Segment{}, errors.New("audio: AAC segment size does not match frame count")
	}
	stream.Frames = stream.Frames[samples/AACFrameSamples:]
	segments, err := SegmentAAC(stream, segment.StartSample)
	if err != nil {
		return Segment{}, err
	}
	return segments[0], nil
}

// RetimeAAC changes only the packed timestamp, keeping the encoded frames.
func RetimeAAC(segment Segment, startSample int64) (Segment, error) {
	payload, err := unpackSegment(segment)
	if err != nil {
		return Segment{}, err
	}
	segment.Bytes = append(id3TimestampTag(startSample), payload...)
	segment.StartSample = startSample
	return segment, nil
}

func unpackSegment(segment Segment) ([]byte, error) {
	tag := id3TimestampTag(segment.StartSample)
	if segment.SampleCount <= 0 || segment.SampleCount > SegmentSamples ||
		segment.SampleCount%AACFrameSamples != 0 || len(segment.Bytes) > maxMixBytes ||
		!bytes.HasPrefix(segment.Bytes, tag) || len(segment.Bytes) == len(tag) {
		return nil, errors.New("audio: invalid packed AAC segment")
	}
	return segment.Bytes[len(tag):], nil
}

type mixOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (w *mixOutput) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.buffer.Len() {
		return 0, errors.New("audio: crossfade exceeded output limit")
	}
	return w.buffer.Write(p)
}
