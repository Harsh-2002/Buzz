// Package audio validates encoded Jellyfin output and prepares shared live
// audio units. No runtime FFmpeg is used.
package audio

import (
	"context"
	"errors"
)

const (
	// MaxRenditionBytes bounds one normalized Jellyfin rendition fetched into
	// memory for playout. The station accepts tracks up to 20 minutes
	// (~24 MB at the 160 kbps normalization target), so 32 MiB leaves room for
	// encoder overhead without risking the 512 MiB production memory limit.
	MaxRenditionBytes = 32 << 20
	// StationSampleRate is the shared station clock rate.
	StationSampleRate = 44100
	// AACFrameSamples is one AAC-LC frame.
	AACFrameSamples = 1024
	// MP3FrameSamples is one MPEG-1 Layer III frame.
	MP3FrameSamples = 1152
	// SegmentFrames is the HLS packed-audio segment size.
	SegmentFrames = 90
	// SegmentSamples is 90 AAC frames, also the AAC/MP3 alignment LCM.
	SegmentSamples = SegmentFrames * AACFrameSamples
)

// Profile identifies one encoded rendition.
type Profile string

const (
	ProfileAAC Profile = "aac"
	ProfileMP3 Profile = "mp3"
)

// MIME returns the expected content type.
func (p Profile) MIME() (string, error) {
	switch p {
	case ProfileAAC:
		return "audio/aac", nil
	case ProfileMP3:
		return "audio/mpeg", nil
	default:
		return "", errors.New("audio: unsupported profile")
	}
}

// StreamInfo describes a validated stream.
type StreamInfo struct {
	Profile     Profile
	SampleRate  int
	Channels    int
	SampleCount int64
	ByteCount   int64
}

// Frame is a validated codec frame. Bytes includes the frame header.
type Frame struct {
	Bytes         []byte
	Samples       int
	MainDataBegin int
}

// AACStream is a validated ADTS stream.
type AACStream struct {
	Info   StreamInfo
	Frames []Frame
}

// MP3Stream is a validated MPEG-1 Layer III stream with tags removed.
type MP3Stream struct {
	Info   StreamInfo
	Frames []Frame
}

// Segment is one immutable delivery unit. Sequence is assigned when appended
// to a live ring; StartSample is an absolute station sample.
type Segment struct {
	Sequence      int64
	Discontinuity int64
	StartSample   int64
	SampleCount   int
	Bytes         []byte
}

// Limits bounds untrusted input.
type Limits struct {
	MaxBytes   int64
	MaxSamples int64
}

// ErrNotImplemented is retained for optional future transports.
var ErrNotImplemented = errors.New("audio: not implemented")

// ErrRenditionTooLarge means Jellyfin produced a rendition over the fetch cap.
var ErrRenditionTooLarge = errors.New("audio: rendition exceeds limit")

// Fetcher retrieves one normalized rendition from the source.
type Fetcher interface {
	Fetch(ctx context.Context, profile Profile, itemID string) ([]byte, error)
}
