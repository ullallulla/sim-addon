package transport

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"needsim/protocol"
)

func requestFrames(t *testing.T, requestID string) ([]byte, []string) {
	t.Helper()
	data, err := os.ReadFile("../fixtures/warrior-export.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var request protocol.Request
	if failure := protocol.DecodeObject(bytes.NewReader(data), &request); failure != nil {
		t.Fatal(failure)
	}
	request.SessionID, request.RequestID = "transport:session", requestID
	data, err = json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := Split(data, request.SessionID, request.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	return data, frames
}

func TestOutOfOrderDuplicateAndExactRequest(t *testing.T) {
	data, frames := requestFrames(t, "transfer:request")
	a, now := NewAssembler(), time.Now()
	for index := len(frames) - 1; index > 0; index-- {
		if err := a.Add(frames[index], now); err != nil {
			t.Fatal(err)
		}
		if err := a.Add(frames[index], now); err != nil {
			t.Fatal(err)
		}
	}
	if a.Latest() != nil || a.Status().Latest.ReceivedFrames != len(frames)-1 {
		t.Fatal("partial payload escaped")
	}
	if err := a.Add(frames[0], now); err != nil {
		t.Fatal(err)
	}
	got := a.Latest()
	if got == nil || got.State != "complete" || got.Sequence != 1 || !bytes.Equal(data, got.Request) {
		t.Fatalf("round trip: %+v", got)
	}
	for _, frame := range frames {
		if err := a.Add(frame, now); err != nil {
			t.Fatal(err)
		}
	}
	if a.Status().Completed != 1 || a.Latest().Sequence != 1 {
		t.Fatal("repeated frames completed another request")
	}
	got.Request[0] = '!'
	if a.Latest().Request[0] != '{' {
		t.Fatal("mutable completed payload escaped")
	}
}

func TestCorruptionAndConflictingDuplicatesCannotComplete(t *testing.T) {
	_, frames := requestFrames(t, "corruption")
	a, now := NewAssembler(), time.Now()
	parts := strings.Split(frames[0], ":")
	chunk, _ := base64.RawURLEncoding.DecodeString(parts[9])
	chunk[10] ^= 1
	parts[9] = base64.RawURLEncoding.EncodeToString(chunk)
	corrupt := strings.Join(parts, ":")
	if err := a.Add(corrupt, now); err != nil {
		t.Fatal(err)
	}
	for _, frame := range frames[1:] {
		_ = a.Add(frame, now)
	}
	if a.Latest() != nil || a.Status().Latest.State != "failed" {
		t.Fatal("corrupt payload completed")
	}
	for _, frame := range frames {
		if err := a.Add(frame, now); err != nil {
			t.Fatal(err)
		}
	}
	if a.Latest() == nil || a.Status().Completed != 1 {
		t.Fatal("clean retransmission did not recover")
	}
	b := NewAssembler()
	_ = b.Add(frames[0], now)
	if err := b.Add(corrupt, now); err == nil {
		t.Fatal("conflicting duplicate accepted")
	}
	if b.Latest() != nil || b.Status().Latest.State != "failed" {
		t.Fatal("conflicting frame leaked payload")
	}
}

func TestExpiryIsNotExtendedByDuplicatesAndRetryBound(t *testing.T) {
	_, frames := requestFrames(t, "timeout")
	a, now := NewAssembler(), time.Now()
	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		if err := a.Add(frames[0], now); err != nil {
			t.Fatal(err)
		}
		_ = a.Add(frames[0], now.Add(IdleTimeout-time.Second))
		a.Expire(now.Add(IdleTimeout))
		status := a.Status()
		if status.Active != 0 || status.Latest.State != "expired" || len(status.Latest.MissingFrames) != len(frames)-1 || a.Latest() != nil {
			t.Fatalf("expiry: %+v", status)
		}
		now = now.Add(IdleTimeout + time.Second)
	}
	if err := a.Add(frames[0], now); err == nil {
		t.Fatal("unbounded retry")
	}
}

func TestTotalLifetimeAndInterleavedIdentities(t *testing.T) {
	a, now := NewAssembler(), time.Now()
	frames, _ := Split(bytes.Repeat([]byte{'x'}, ChunkBytes*16), "s", "long")
	for index := range 8 {
		if err := a.Add(frames[index], now.Add(time.Duration(index)*119*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	a.Expire(now.Add(TotalTimeout))
	if a.Status().Active != 0 || a.Status().Expired != 1 || a.Latest() != nil {
		t.Fatal("unique frames bypassed total expiry")
	}
	b := NewAssembler()
	one, first := requestFrames(t, "one")
	two, second := requestFrames(t, "two")
	for index := 0; index < max(len(first), len(second)); index++ {
		if index < len(first) {
			if err := b.Add(first[index], now); err != nil {
				t.Fatal(err)
			}
		}
		if index < len(second) {
			if err := b.Add(second[index], now); err != nil {
				t.Fatal(err)
			}
		}
	}
	if b.Status().Completed != 2 || b.Status().Active != 0 {
		t.Fatal("interleaved snapshots were lost")
	}
	got := b.Latest().Request
	if !bytes.Equal(got, one) && !bytes.Equal(got, two) {
		t.Fatal("interleaved frames mixed payloads")
	}
}

func TestMetadataConflictsAndUTF8RoundTrip(t *testing.T) {
	data, frames := requestFrames(t, "unicode")
	a, now := NewAssembler(), time.Now()
	if err := a.Add(frames[0], now); err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(frames[1], ":")
	parts[8] = strings.Repeat("0", 64)
	if err := a.Add(strings.Join(parts, ":"), now); err == nil {
		t.Fatal("conflicting digest accepted")
	}
	for _, frame := range frames[1:] {
		if err := a.Add(frame, now); err != nil {
			t.Fatal(err)
		}
	}
	if a.Status().Completed != 1 {
		t.Fatal("metadata conflict destroyed the original transfer")
	}
	data = bytes.Replace(data, []byte("Dark Iron Plate"), []byte(strings.Repeat("É中", 100)), 1)
	encoded, err := Split(data, "transport:session", "unicode")
	if err != nil {
		t.Fatal(err)
	}
	b := NewAssembler()
	for _, frame := range encoded {
		if err := b.Add(frame, now); err != nil {
			t.Fatal(err)
		}
	}
	if b.Latest() == nil || b.Latest().State != "complete" || !bytes.Equal(b.Latest().Request, data) {
		t.Fatal("UTF-8 changed across byte chunks")
	}
}

func TestIncompleteAndUnsupportedStayExplicit(t *testing.T) {
	data, _ := requestFrames(t, "incomplete")
	var request protocol.Request
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	request.Snapshot.Complete = false
	request.Snapshot.MissingFields = []string{"character.talents"}
	request.Character.Talents = []protocol.Talent{}
	data, _ = json.Marshal(request)
	frames, _ := Split(data, request.SessionID, request.RequestID)
	a, now := NewAssembler(), time.Now()
	for _, frame := range frames {
		if err := a.Add(frame, now); err != nil {
			t.Fatal(err)
		}
	}
	got := a.Latest()
	if got == nil || got.State != "unsupported" || got.ValidationError == nil || got.ValidationError.Code != "incomplete_snapshot" || a.Status().Completed != 0 {
		t.Fatalf("incomplete snapshot accepted: %+v", got)
	}
	if !bytes.Contains(got.Request, []byte(`"complete":false`)) {
		t.Fatal("completeness markers were lost")
	}
}

func TestMalformedJSONAndIdentityMismatch(t *testing.T) {
	data, _ := requestFrames(t, "identity")
	for _, payload := range [][]byte{
		[]byte(`{"session_id":"transport:session","request_id":"identity","protocol_version":1,"protocol_version":1}`),
		append(bytes.Clone(data), []byte("{}")...),
		data,
	} {
		frames, _ := Split(payload, "different", "identity")
		a := NewAssembler()
		for _, frame := range frames {
			_ = a.Add(frame, time.Now())
		}
		if a.Latest() != nil || a.Status().Latest.State != "failed" {
			t.Fatal("invalid JSON/identity became a request")
		}
	}
}

func TestFrameValidationAndLimits(t *testing.T) {
	_, frames := requestFrames(t, "fields")
	valid := strings.Split(frames[0], ":")
	for index, values := range map[int][]string{
		2: {"2", "01"}, 3: {"", "Zg==", "Zg\n", "@@"}, 4: {"AA", strings.Repeat("YQ", 200)},
		5: {"0", "01", "-1", "257", "9999999"}, 6: {"0", "257", "1"},
		7: {"0", "98305", "9999999"}, 8: {"FFFF", strings.Repeat("F", 64), strings.Repeat("z", 64)},
		9: {"", "AA==", "AAA", strings.Repeat("A", 1025)},
	} {
		for _, value := range values {
			parts := append([]string(nil), valid...)
			parts[index] = value
			if _, err := Parse(strings.Join(parts, ":")); err == nil {
				t.Fatalf("accepted field %d: %q", index, value)
			}
		}
	}
	if _, err := Parse(frames[0] + ":extra"); err == nil {
		t.Fatal("extra field accepted")
	}
	maximum, err := Split(bytes.Repeat([]byte{'x'}, MaxPayload), strings.Repeat("a", 128), strings.Repeat("b", 128))
	if err != nil || len(maximum) != MaxFrames {
		t.Fatal("maximum payload split failed")
	}
	for _, frame := range maximum {
		if _, err := Parse(frame); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Split(make([]byte, MaxPayload+1), "s", "r"); err == nil {
		t.Fatal("oversized payload accepted")
	}
}

func TestActiveAndIdentityCachesAreBounded(t *testing.T) {
	a, now := NewAssembler(), time.Now()
	for index := 0; index < MaxActive+1; index++ {
		_, frames := requestFrames(t, string(rune('a'+index)))
		err := a.Add(frames[0], now)
		if (index < MaxActive) != (err == nil) {
			t.Fatalf("active limit: %d %v", index, err)
		}
	}
	if a.Status().Active != MaxActive {
		t.Fatal("unbounded active assemblies")
	}
	// Short invalid JSON still creates bounded terminal identity tombstones.
	b := NewAssembler()
	for index := 0; index < MaxRemembered+20; index++ {
		frames, _ := Split([]byte(`{}`), "s", "r"+strconv.Itoa(index))
		_ = b.Add(frames[0], now)
	}
	if len(b.records) > MaxRemembered || len(b.order) > MaxRemembered {
		t.Fatal("unbounded identity cache")
	}
}

func FuzzFrameParse(f *testing.F) {
	frames, _ := Split([]byte(`{}`), "session", "request")
	f.Add(frames[0])
	f.Add("NEEDSIM:FRAME:1:")
	f.Fuzz(func(t *testing.T, text string) {
		frame, err := Parse(text)
		if err == nil && (frame.Count > MaxFrames || frame.Index < 1 || frame.Index > frame.Count || len(frame.Data) > ChunkBytes || frame.Length > MaxPayload) {
			t.Fatal("invalid accepted frame")
		}
	})
}
