package screenshots

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/needsim-test.jpg")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, directory, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func await(t *testing.T, w *Watcher, condition func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		status := w.Status()
		if condition(status) {
			return status
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("watcher did not reach expected state: %+v", w.Status())
	return Status{}
}

func testWatcher(t *testing.T, directory string, configure func(*Watcher)) *Watcher {
	t.Helper()
	w, err := start(t.Context(), Config{Directory: directory, Workers: 2}, func(w *Watcher) {
		w.poll, w.settle, w.lifetime = 5*time.Millisecond, 30*time.Millisecond, time.Second
		if configure != nil {
			configure(w)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w
}

func qrImage(t *testing.T, payload string) []byte {
	t.Helper()
	matrix, err := qrcode.NewQRCodeWriter().EncodeWithoutHint(payload, gozxing.BarcodeFormat_QR_CODE, 320, 320)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(image.Rect(0, 0, matrix.GetWidth(), matrix.GetHeight()))
	for y := range matrix.GetHeight() {
		for x := range matrix.GetWidth() {
			value := uint8(255)
			if matrix.Get(x, y) {
				value = 0
			}
			img.SetGray(x, y, color.Gray{Y: value})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestRealLuaRendererJPGDecodes(t *testing.T) {
	directory := t.TempDir()
	path := writeFile(t, directory, "test.jpg", fixture(t))
	info, _ := os.Stat(path)
	result := decode(t.Context(), decodeJob{directory: directory, name: "test.jpg", info: info})
	if result.err != nil || len(result.payloads) != 1 || result.payloads[0] != TestPayload || len(result.digest) != 64 {
		t.Fatalf("synthetic Lua renderer JPG: %+v", result)
	}
}

func TestWatchReceiptDedupeAndUntouchedFiles(t *testing.T) {
	directory := t.TempDir()
	data := fixture(t)
	writeFile(t, directory, "already-there.jpg", data)
	w := testWatcher(t, directory, nil)
	path := writeFile(t, directory, "WoWScrnShot.JPG", data)
	status := await(t, w, func(s Status) bool { return s.Received == 1 && s.Pending == 0 })
	if status.Latest.Payload != TestPayload || status.Latest.Filename != "WoWScrnShot.JPG" || status.Latest.Sequence != 1 || status.Latest.ReceivedAt.IsZero() {
		t.Fatalf("receipt: %+v", status)
	}
	// Returned status snapshots cannot mutate the retained receipt.
	status.Latest.Payload = "changed"
	if w.Status().Latest.Payload != TestPayload {
		t.Fatal("mutable status escaped")
	}
	writeFile(t, directory, "duplicate.jpeg", data)
	await(t, w, func(s Status) bool { return s.Duplicates == 1 && s.Pending == 0 })
	if w.Status().Received != 1 {
		t.Fatal("duplicate JPG produced another receipt")
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatal("watcher modified the screenshot")
	}
	entries, _ := os.ReadDir(directory)
	if len(entries) != 3 {
		t.Fatalf("watcher wrote or removed a file: %v", entries)
	}
}

func TestUnrelatedAndUnsupportedQRsDoNotBecomeReceipts(t *testing.T) {
	directory := t.TempDir()
	w := testWatcher(t, directory, nil)
	writeFile(t, directory, "foreign.png", qrImage(t, "https://example.org/unrelated"))
	writeFile(t, directory, "future.png", qrImage(t, Prefix+"FRAME:99:unsupported"))
	writeFile(t, directory, "wrong-case.png", qrImage(t, "needsim:TEST:1:HELLO-WOW"))
	writeFile(t, directory, "extra-byte.png", qrImage(t, TestPayload+"\n"))
	var plain bytes.Buffer
	if err := png.Encode(&plain, image.NewGray(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	writeFile(t, directory, "ordinary.png", plain.Bytes())
	status := await(t, w, func(s Status) bool { return s.Processed == 5 && s.Pending == 0 })
	if status.Received != 0 || status.Latest != nil || status.Ignored != 5 || status.Unsupported != 2 {
		t.Fatalf("unrelated input accepted: %+v", status)
	}
	writeFile(t, directory, "afterwards.jpg", fixture(t))
	await(t, w, func(s Status) bool { return s.Received == 1 })
}

func TestPartialCorruptAndZeroLengthFilesDoNotBlockLaterCaptures(t *testing.T) {
	directory := t.TempDir()
	w := testWatcher(t, directory, nil)
	data := fixture(t)
	writeFile(t, directory, "partial.jpg", data[:len(data)/2])
	writeFile(t, directory, "corrupt.jpg", []byte("not an image"))
	writeFile(t, directory, "empty.jpg", nil)
	// Wait beyond settling so the partial image is actually attempted.
	await(t, w, func(s Status) bool { return s.Pending == 3 })
	time.Sleep(80 * time.Millisecond)
	if w.Status().Received != 0 {
		t.Fatal("partial file became a receipt")
	}
	writeFile(t, directory, "good.jpg", data)
	await(t, w, func(s Status) bool { return s.Received == 1 })
	writeFile(t, directory, "partial.jpg", data)
	status := await(t, w, func(s Status) bool { return s.Failed >= 2 && s.Pending == 0 })
	if status.Received != 1 || status.Duplicates != 1 {
		t.Fatalf("partial completion was not deduplicated: %+v", status)
	}
}

func TestAtomicRenameAndReplacement(t *testing.T) {
	directory := t.TempDir()
	w := testWatcher(t, directory, nil)
	path := writeFile(t, directory, "incoming.tmp", fixture(t))
	if err := os.Rename(path, filepath.Join(directory, "capture.jpg")); err != nil {
		t.Fatal(err)
	}
	await(t, w, func(s Status) bool { return s.Received == 1 })
	writeFile(t, directory, "capture.jpg", qrImage(t, TestPayload))
	await(t, w, func(s Status) bool { return s.Received == 2 && s.Pending == 0 })
}

func TestMultipleSymbolsFindOurPayload(t *testing.T) {
	directory := t.TempDir()
	w := testWatcher(t, directory, nil)
	canvas := image.NewGray(image.Rect(0, 0, 640, 320))
	for index, payload := range []string{"unrelated QR", TestPayload} {
		img, err := png.Decode(bytes.NewReader(qrImage(t, payload)))
		if err != nil {
			t.Fatal(err)
		}
		draw.Draw(canvas, image.Rect(index*320, 0, (index+1)*320, 320), img, image.Point{}, draw.Src)
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, canvas); err != nil {
		t.Fatal(err)
	}
	writeFile(t, directory, "multiple.png", encoded.Bytes())
	await(t, w, func(s Status) bool { return s.Received == 1 && s.Pending == 0 })
}

func TestReplacementDuringDecodeCannotPublishOldPayload(t *testing.T) {
	directory := t.TempDir()
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	w := testWatcher(t, directory, func(w *Watcher) {
		w.decoder = func(ctx context.Context, job decodeJob) decodeResult {
			if calls.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return decodeResult{job: job, digest: "old contents", payloads: []string{TestPayload}}
			}
			return decode(ctx, job)
		}
	})
	writeFile(t, directory, "changing.jpg", fixture(t))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("decoder did not start")
	}
	writeFile(t, directory, "changing.jpg", qrImage(t, Prefix+"UNKNOWN"))
	close(release)
	status := await(t, w, func(s Status) bool { return s.Unsupported == 1 && s.Pending == 0 })
	if status.Received != 0 || status.Latest != nil {
		t.Fatalf("published a stale capture: %+v", status)
	}
	writeFile(t, directory, "next.jpg", fixture(t))
	await(t, w, func(s Status) bool { return s.Received == 1 })
}

func TestChangedAndSymlinkFilesAreNotRead(t *testing.T) {
	directory := t.TempDir()
	path := writeFile(t, directory, "capture.jpg", fixture(t))
	before, _ := os.Stat(path)
	writeFile(t, directory, "capture.jpg", []byte("changed"))
	if _, err := readStable(path, before); err != errChanged {
		t.Fatalf("changed file accepted: %v", err)
	}
	link := filepath.Join(directory, "symlink.jpg")
	if err := os.Symlink(path, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	info, _ := os.Stat(link)
	if _, err := readStable(link, info); err == nil {
		t.Fatal("symlink accepted")
	}
	w := testWatcher(t, directory, nil)
	writeFile(t, directory, "ignored.txt", fixture(t))
	if err := os.Mkdir(filepath.Join(directory, "directory.jpg"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, directory, "capture.jpg", fixture(t))
	await(t, w, func(s Status) bool { return s.Received == 1 && s.Pending == 0 })
}

func TestFileAndPixelLimits(t *testing.T) {
	directory := t.TempDir()
	w := testWatcher(t, directory, nil)
	file, err := os.Create(filepath.Join(directory, "huge.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(MaxBytes + 1); err != nil {
		t.Fatal(err)
	}
	file.Close()
	// A valid PNG header advertising a huge image; must reject before allocating.
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	oversized := data.Bytes()
	binary.BigEndian.PutUint32(oversized[16:20], 8192)
	binary.BigEndian.PutUint32(oversized[20:24], 8192)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	writeFile(t, directory, "huge.png", oversized)
	writeFile(t, directory, "valid.jpg", fixture(t))
	status := await(t, w, func(s Status) bool { return s.Received == 1 && s.Failed == 2 && s.Pending == 0 })
	if status.Processed != 1 {
		t.Fatalf("oversized input reached decoder: %+v", status)
	}
}

func TestBoundedPoolAndCancellation(t *testing.T) {
	directory := t.TempDir()
	var active, maximum atomic.Int32
	w := testWatcher(t, directory, func(w *Watcher) {
		w.decoder = func(ctx context.Context, job decodeJob) decodeResult {
			count := active.Add(1)
			defer active.Add(-1)
			for old := maximum.Load(); count > old && !maximum.CompareAndSwap(old, count); old = maximum.Load() {
			}
			<-ctx.Done()
			return decodeResult{job: job, err: ctx.Err()}
		}
	})
	for index := range 40 {
		writeFile(t, directory, fmt.Sprintf("%03d.jpg", index), []byte("queued"))
	}
	await(t, w, func(s Status) bool { return s.Pending == 40 && s.Active >= 2 })
	deadline := time.Now().Add(time.Second)
	for maximum.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	w.Close()
	if maximum.Load() != 2 || active.Load() != 0 || w.Status().State != "stopped" {
		t.Fatalf("pool not bounded/joined: max=%d active=%d status=%+v", maximum.Load(), active.Load(), w.Status())
	}
}

func TestPendingLimitIsVisibleAndRecovers(t *testing.T) {
	directory := t.TempDir()
	w := testWatcher(t, directory, func(w *Watcher) { w.lifetime = 500 * time.Millisecond })
	for index := range maxPending + 10 {
		writeFile(t, directory, fmt.Sprintf("empty-%03d.jpg", index), nil)
	}
	status := await(t, w, func(s Status) bool { return s.Dropped > 0 })
	if status.Pending > maxPending || status.Warning == "" {
		t.Fatalf("unbounded/silent backlog: %+v", status)
	}
	await(t, w, func(s Status) bool { return s.Pending == 0 })
	writeFile(t, directory, "new.jpg", fixture(t))
	await(t, w, func(s Status) bool { return s.Received == 1 })
}

func TestDirectoryRemovalAndRecovery(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "screenshots")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	w := testWatcher(t, directory, nil)
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	await(t, w, func(s Status) bool { return s.State == "unavailable" })
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	await(t, w, func(s Status) bool { return s.State == "watching" })
	writeFile(t, directory, "after-recovery.jpg", fixture(t))
	await(t, w, func(s Status) bool { return s.Received == 1 })
}

func TestConfigAndCacheLimits(t *testing.T) {
	for _, config := range []Config{
		{}, {Directory: t.TempDir(), Workers: -1}, {Directory: t.TempDir(), Workers: 5},
		{Directory: filepath.Join(t.TempDir(), "missing")},
	} {
		if w, err := New(t.Context(), config); err == nil {
			w.Close()
			t.Fatalf("accepted invalid config: %+v", config)
		}
	}
	cache := newLRU()
	for index := range recentLimit + 1 {
		cache.add(fmt.Sprint(index), nil)
	}
	if len(cache.items) != recentLimit || cache.order.Len() != recentLimit {
		t.Fatal("unbounded cache")
	}
	if _, found := cache.get("0"); found {
		t.Fatal("oldest entry retained")
	}
	cache.add("1", nil)
	cache.add("next", nil)
	if _, found := cache.get("1"); !found {
		t.Fatal("recent entry evicted")
	}
}
