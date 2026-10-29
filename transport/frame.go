// Package transport defines the bounded, uncompressed screenshot frame wire format.
package transport

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	Version      = 1
	FramePrefix  = "NEEDSIM:FRAME:1:"
	ChunkBytes   = 384
	MaxFrames    = 256
	MaxPayload   = ChunkBytes * MaxFrames
	MaxFrameText = 1024
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
var encoded = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var decimal = regexp.MustCompile(`^[1-9][0-9]{0,5}$`)

type Frame struct {
	SessionID, RequestID string
	Index, Count, Length int
	SHA256               string
	Data                 []byte
}

func decode64(value string) ([]byte, error) {
	if !encoded.MatchString(value) {
		return nil, errors.New("frame contains invalid base64url")
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || base64.RawURLEncoding.EncodeToString(data) != value {
		return nil, errors.New("frame base64url must be canonical and unpadded")
	}
	return data, nil
}

func Parse(text string) (*Frame, error) {
	if len(text) > MaxFrameText || !strings.HasPrefix(text, FramePrefix) {
		return nil, errors.New("unsupported or oversized QR frame")
	}
	parts := strings.Split(text, ":")
	if len(parts) != 10 {
		return nil, errors.New("frame must contain exactly ten fields")
	}
	frame := &Frame{SHA256: parts[8]}
	for index, field := range []string{parts[3], parts[4]} {
		data, err := decode64(field)
		if err != nil || !identifier.Match(data) {
			return nil, errors.New("invalid frame session/request identity")
		}
		if index == 0 {
			frame.SessionID = string(data)
		} else {
			frame.RequestID = string(data)
		}
	}
	for index, field := range []string{parts[5], parts[6], parts[7]} {
		if !decimal.MatchString(field) {
			return nil, errors.New("frame integers must be canonical positive decimals")
		}
		value, _ := strconv.Atoi(field)
		switch index {
		case 0:
			frame.Index = value
		case 1:
			frame.Count = value
		case 2:
			frame.Length = value
		}
	}
	if frame.Length > MaxPayload || frame.Count > MaxFrames || frame.Count != (frame.Length+ChunkBytes-1)/ChunkBytes || frame.Index > frame.Count {
		return nil, errors.New("frame index/count/length exceeds limits or is inconsistent")
	}
	if len(frame.SHA256) != 64 || strings.ToLower(frame.SHA256) != frame.SHA256 {
		return nil, errors.New("frame digest must be 64 lowercase hexadecimal digits")
	}
	if _, err := hex.DecodeString(frame.SHA256); err != nil {
		return nil, errors.New("invalid frame SHA-256")
	}
	data, err := decode64(parts[9])
	if err != nil {
		return nil, err
	}
	want := ChunkBytes
	if frame.Index == frame.Count {
		want = frame.Length - (frame.Count-1)*ChunkBytes
	}
	if len(data) != want {
		return nil, errors.New("frame chunk has an unexpected byte length")
	}
	frame.Data = data
	return frame, nil
}

// Split is also used by diagnostic fixtures. Production addon frames use the
// matching Lua implementation; screenshot reception never creates new IDs.
func Split(data []byte, sessionID, requestID string) ([]string, error) {
	if len(data) == 0 || len(data) > MaxPayload || !identifier.MatchString(sessionID) || !identifier.MatchString(requestID) {
		return nil, errors.New("invalid snapshot size or identity")
	}
	digest := sha256.Sum256(data)
	count := (len(data) + ChunkBytes - 1) / ChunkBytes
	frames := make([]string, 0, count)
	for index := range count {
		end := min(len(data), (index+1)*ChunkBytes)
		frames = append(frames, fmt.Sprintf("%s%s:%s:%d:%d:%d:%x:%s", FramePrefix,
			base64.RawURLEncoding.EncodeToString([]byte(sessionID)), base64.RawURLEncoding.EncodeToString([]byte(requestID)),
			index+1, count, len(data), digest, base64.RawURLEncoding.EncodeToString(data[index*ChunkBytes:end])))
	}
	return frames, nil
}
