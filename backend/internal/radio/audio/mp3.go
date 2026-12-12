package audio

import (
	"bytes"
	"fmt"
)

var mpeg1Layer3Bitrates = [...]int{
	0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0,
}

// ParseMP3 validates an MPEG-1 Layer III stereo 44.1 kHz stream, stripping
// bounded ID3v2 tags, ID3v1 trailers and a positively identified first
// Xing/Info/VBRI metadata frame.
func ParseMP3(src []byte, limits Limits) (*MP3Stream, error) {
	if len(src) == 0 {
		return nil, fmt.Errorf("audio: empty MP3 stream")
	}
	if limits.MaxBytes > 0 && int64(len(src)) > limits.MaxBytes {
		return nil, fmt.Errorf("audio: MP3 stream exceeds %d bytes", limits.MaxBytes)
	}
	start, err := stripID3v2(src)
	if err != nil {
		return nil, err
	}
	end := len(src)
	if end-start >= 128 && string(src[end-128:end-125]) == "TAG" {
		end -= 128
	}
	if start >= end {
		return nil, fmt.Errorf("audio: MP3 stream has no audio after tags")
	}

	frames := make([]Frame, 0, (end-start)/417)
	offset := start
	sawMetadataFrame := false
	for offset < end {
		if end-offset < 4 {
			return nil, fmt.Errorf("audio: truncated MP3 header at byte %d", offset)
		}
		b0, b1, b2, b3 := src[offset], src[offset+1], src[offset+2], src[offset+3]
		if b0 != 0xFF || b1&0xE0 != 0xE0 {
			return nil, fmt.Errorf("audio: MP3 sync invalid at byte %d", offset)
		}
		version := (b1 >> 3) & 3
		layer := (b1 >> 1) & 3
		if version != 3 {
			return nil, fmt.Errorf("audio: MP3 is not MPEG-1")
		}
		if layer != 1 {
			return nil, fmt.Errorf("audio: MP3 is not Layer III")
		}
		bitrateIndex := int(b2 >> 4)
		if bitrateIndex == 0 || bitrateIndex == 15 {
			return nil, fmt.Errorf("audio: MP3 free/invalid bitrate at byte %d", offset)
		}
		bitrate := mpeg1Layer3Bitrates[bitrateIndex]
		sampleRateIndex := int((b2 >> 2) & 3)
		if sampleRateIndex != 0 {
			return nil, fmt.Errorf("audio: MP3 sample rate is not 44.1 kHz")
		}
		channelMode := int(b3 >> 6)
		if channelMode != 0 && channelMode != 1 {
			return nil, fmt.Errorf("audio: MP3 is not stereo/joint-stereo")
		}
		padding := int((b2 >> 1) & 1)
		frameLen := 144*bitrate*1000/44100 + padding
		headerSize := 4
		if b1&1 == 0 {
			headerSize = 6
		}
		if frameLen < headerSize+32 {
			return nil, fmt.Errorf("audio: MP3 frame length %d too small", frameLen)
		}
		if offset+frameLen > end {
			return nil, fmt.Errorf("audio: truncated MP3 frame at byte %d", offset)
		}
		frameBytes := src[offset : offset+frameLen]
		mainDataBegin := int(frameBytes[headerSize])<<1 | int(frameBytes[headerSize+1]>>7)

		if !sawMetadataFrame && offset == start {
			sawMetadataFrame = true
			xingOffset := headerSize + 32
			if xingOffset+4 <= len(frameBytes) {
				marker := string(frameBytes[xingOffset : xingOffset+4])
				if marker == "Xing" || marker == "Info" || marker == "VBRI" {
					offset += frameLen
					continue
				}
			}
		}
		frames = append(frames, Frame{
			Bytes:         frameBytes,
			Samples:       MP3FrameSamples,
			MainDataBegin: mainDataBegin,
		})
		offset += frameLen
	}
	if len(frames) == 0 {
		return nil, fmt.Errorf("audio: no MP3 audio frames")
	}
	sampleCount := int64(len(frames)) * MP3FrameSamples
	if limits.MaxSamples > 0 && sampleCount > limits.MaxSamples {
		return nil, fmt.Errorf("audio: MP3 stream exceeds %d samples", limits.MaxSamples)
	}
	return &MP3Stream{
		Info: StreamInfo{
			Profile:     ProfileMP3,
			SampleRate:  StationSampleRate,
			Channels:    2,
			SampleCount: sampleCount,
			ByteCount:   int64(end - start),
		},
		Frames: frames,
	}, nil
}

func stripID3v2(src []byte) (int, error) {
	offset := 0
	for len(src)-offset >= 10 && bytes.Equal(src[offset:offset+3], []byte("ID3")) {
		version := src[offset+3]
		if version < 2 || version > 4 {
			return 0, fmt.Errorf("audio: unsupported ID3v2 version %d", version)
		}
		size, err := decodeSyncSafe(src[offset+6 : offset+10])
		if err != nil {
			return 0, fmt.Errorf("audio: invalid ID3v2 size: %w", err)
		}
		total := 10 + size
		if version == 4 && src[offset+5]&0x10 != 0 {
			total += 10 // footer
		}
		if total > len(src)-offset {
			return 0, fmt.Errorf("audio: truncated ID3v2 tag")
		}
		offset += total
	}
	return offset, nil
}

func decodeSyncSafe(src []byte) (int, error) {
	value := 0
	for _, b := range src {
		if b&0x80 != 0 {
			return 0, fmt.Errorf("non-syncsafe byte")
		}
		value = (value << 7) | int(b)
	}
	return value, nil
}
