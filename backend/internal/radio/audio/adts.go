package audio

import (
	"encoding/binary"
	"fmt"
)

// ParseAAC validates a complete ADTS AAC-LC stream at 44.1 kHz stereo with one
// 1024-sample raw data block per frame.
func ParseAAC(src []byte, limits Limits) (*AACStream, error) {
	if len(src) == 0 {
		return nil, fmt.Errorf("audio: empty AAC stream")
	}
	if limits.MaxBytes > 0 && int64(len(src)) > limits.MaxBytes {
		return nil, fmt.Errorf("audio: AAC stream exceeds %d bytes", limits.MaxBytes)
	}
	frames := make([]Frame, 0, len(src)/256)
	offset := 0
	remaining := len(src)
	for offset < remaining {
		if remaining-offset < 7 {
			return nil, fmt.Errorf("audio: truncated ADTS header at byte %d", offset)
		}
		b0, b1 := src[offset], src[offset+1]
		if b0 != 0xFF || b1&0xF6 != 0xF0 {
			return nil, fmt.Errorf("audio: ADTS sync/layer invalid at byte %d", offset)
		}
		headerLen := 7
		if b1&1 == 0 {
			headerLen = 9
		}
		if remaining-offset < headerLen {
			return nil, fmt.Errorf("audio: truncated ADTS CRC header at byte %d", offset)
		}
		profile := (src[offset+2] >> 6) & 0x3
		if profile != 1 {
			return nil, fmt.Errorf("audio: ADTS profile %d is not AAC-LC", profile)
		}
		sampleRateIndex := (src[offset+2] >> 2) & 0xF
		if sampleRateIndex != 4 {
			return nil, fmt.Errorf("audio: ADTS sample rate index %d is not 44100 Hz", sampleRateIndex)
		}
		channels := ((src[offset+2] & 1) << 2) | ((src[offset+3] >> 6) & 3)
		if channels != 2 {
			return nil, fmt.Errorf("audio: ADTS channel configuration %d is not stereo", channels)
		}
		frameLen := (int(src[offset+3]&3) << 11) |
			(int(src[offset+4]) << 3) |
			int((src[offset+5]>>5)&7)
		if frameLen < headerLen || frameLen > remaining-offset {
			return nil, fmt.Errorf("audio: ADTS frame length %d invalid at byte %d", frameLen, offset)
		}
		if src[offset+6]&3 != 0 {
			return nil, fmt.Errorf("audio: ADTS frame has multiple raw data blocks at byte %d", offset)
		}
		frames = append(frames, Frame{
			Bytes:   src[offset : offset+frameLen],
			Samples: AACFrameSamples,
		})
		offset += frameLen
	}
	if len(frames) == 0 {
		return nil, fmt.Errorf("audio: no ADTS frames")
	}
	sampleCount := int64(len(frames)) * AACFrameSamples
	if limits.MaxSamples > 0 && sampleCount > limits.MaxSamples {
		return nil, fmt.Errorf("audio: AAC stream exceeds %d samples", limits.MaxSamples)
	}
	return &AACStream{
		Info: StreamInfo{
			Profile:     ProfileAAC,
			SampleRate:  StationSampleRate,
			Channels:    2,
			SampleCount: sampleCount,
			ByteCount:   int64(len(src)),
		},
		Frames: frames,
	}, nil
}

// SegmentAAC packs every frame into segments of up to 90 frames. Each
// segment begins with the HLS ID3 PRIV timestamp.
func SegmentAAC(stream *AACStream, firstSample int64) ([]Segment, error) {
	if stream == nil || len(stream.Frames) == 0 {
		return nil, fmt.Errorf("audio: no AAC frames to segment")
	}
	if firstSample < 0 {
		return nil, fmt.Errorf("audio: negative first sample")
	}
	segments := make([]Segment, 0, (len(stream.Frames)+SegmentFrames-1)/SegmentFrames)
	for index := 0; index < len(stream.Frames); {
		count := min(SegmentFrames, len(stream.Frames)-index)
		// Keep the final segment long enough for a fade without adding silence
		// or losing audio. Move a whole AAC/MP3 alignment unit.
		if rest := len(stream.Frames) - index - count; rest > 0 && rest < CrossfadeFrames {
			count -= CrossfadeFrames
		}
		frames := stream.Frames[index : index+count]
		startSample := firstSample + int64(index)*AACFrameSamples
		tag := id3TimestampTag(startSample)
		size := len(tag)
		for _, frame := range frames {
			size += len(frame.Bytes)
		}
		data := make([]byte, 0, size)
		data = append(data, tag...)
		for _, frame := range frames {
			data = append(data, frame.Bytes...)
		}
		segments = append(segments, Segment{
			StartSample: startSample,
			SampleCount: len(frames) * AACFrameSamples,
			Bytes:       data,
		})
		index += count
	}
	return segments, nil
}

func id3TimestampTag(startSample int64) []byte {
	owner := []byte("com.apple.streaming.transportStreamTimestamp\x00")
	body := make([]byte, len(owner)+8)
	copy(body, owner)
	timestamp := (startSample * 90000 / StationSampleRate) & ((1 << 33) - 1)
	binary.BigEndian.PutUint64(body[len(owner):], uint64(timestamp))

	frameHeader := make([]byte, 10)
	copy(frameHeader[0:4], "PRIV")
	putSyncSafe(frameHeader[4:8], len(body))
	frameHeader[8] = 0
	frameHeader[9] = 0
	frame := append(frameHeader, body...)

	tagHeader := make([]byte, 10)
	copy(tagHeader[0:3], "ID3")
	tagHeader[3] = 4
	tagHeader[4] = 0
	tagHeader[5] = 0
	putSyncSafe(tagHeader[6:10], len(frame))
	return append(tagHeader, frame...)
}

func putSyncSafe(dst []byte, value int) {
	dst[0] = byte((value >> 21) & 0x7F)
	dst[1] = byte((value >> 14) & 0x7F)
	dst[2] = byte((value >> 7) & 0x7F)
	dst[3] = byte(value & 0x7F)
}
