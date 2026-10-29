// Package screenshots receives diagnostic QR payloads from local screenshots.
// It never writes screenshots or submits simulation jobs.
package screenshots

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"

	"github.com/makiuchi-d/gozxing"
	qr "github.com/makiuchi-d/gozxing/multi/qrcode"
)

const (
	Prefix      = "NEEDSIM:"
	TestPayload = "NEEDSIM:TEST:1:HELLO-WOW"
	MaxBytes    = 32 << 20
	MaxPixels   = 16 << 20
)

var errChanged = errors.New("screenshot changed while being read")

func sameFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Read only an unchanged regular file; check both its open handle and directory
// entry, so a rename/replacement during reading cannot mix two file versions.
func readStable(path string, expected os.FileInfo) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular screenshot")
	}
	if before.Size() <= 0 || before.Size() > MaxBytes {
		return nil, fmt.Errorf("screenshot must be between 1 byte and %d bytes", MaxBytes)
	}
	if !sameFile(before, expected) {
		return nil, errChanged
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameFile(before, opened) {
		return nil, errChanged
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	after, statErr := file.Stat()
	entry, entryErr := os.Lstat(path)
	if statErr != nil || entryErr != nil || !entry.Mode().IsRegular() ||
		!sameFile(before, after) || !sameFile(before, entry) || int64(len(data)) != before.Size() {
		return nil, errChanged
	}
	return data, nil
}

type decodeResult struct {
	job      decodeJob
	payloads []string
	digest   string
	err      error
	retry    bool
}

func decode(ctx context.Context, job decodeJob) (result decodeResult) {
	result.job = job
	// Contain decoder panics within the fixed worker pool.
	defer func() {
		if recover() != nil {
			result.err, result.retry = errors.New("image decoder failed"), false
		}
	}()
	data, err := readStable(filepath.Join(job.directory, job.name), job.info)
	if err != nil {
		result.err, result.retry = err, true
		return
	}
	digest := sha256.Sum256(data)
	result.digest = hex.EncodeToString(digest[:])
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		result.err, result.retry = errors.New("screenshot image is incomplete or invalid"), true
		return
	}
	if (format != "jpeg" && format != "png") || config.Width <= 0 || config.Height <= 0 ||
		config.Width > 8192 || config.Height > 8192 || int64(config.Width)*int64(config.Height) > MaxPixels {
		result.err = fmt.Errorf("only JPEG/PNG screenshots up to %d pixels and 8192 pixels per side are supported", MaxPixels)
		return
	}
	if ctx.Err() != nil {
		result.err = ctx.Err()
		return
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		result.err, result.retry = errors.New("screenshot image is incomplete or invalid"), true
		return
	}
	if ctx.Err() != nil {
		result.err = ctx.Err()
		return
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		result.err = err
		return
	}
	results, err := qr.NewQRCodeMultiReader().DecodeMultiple(bitmap, nil)
	if err != nil {
		// A valid ordinary screenshot without a readable QR is not a failure.
		var notFound gozxing.NotFoundException
		if !errors.As(err, &notFound) {
			result.err = errors.New("QR decoding failed")
		}
		return
	}
	for _, symbol := range results {
		result.payloads = append(result.payloads, symbol.GetText())
	}
	return
}
