package screenshots

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"needsim/protocol"
	"needsim/transport"
)

func TestLuaSnapshotScreenshotRoundTrip(t *testing.T) {
	var lua string
	for _, name := range []string{"lua5.1", "luajit", "lua"} {
		if path, err := exec.LookPath(name); err == nil {
			lua = path
			break
		}
	}
	if lua == "" {
		t.Skip("Lua required for actual addon multipart rendering")
	}
	// Track child-process source inputs in Go's test cache.
	for _, pattern := range []string{"../addon/NeedSim/*.lua", "../addon/NeedSim/Libs/*.lua", "../addon/tests/*.lua"} {
		paths, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if _, err := os.ReadFile(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	cmd := exec.Command(lua, "../addon/tests/transfer_render.lua")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("addon renderer: %v\n%s", err, stderr.String())
	}
	var original []byte
	var images [][]byte
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 65536), 1<<20)
	for scanner.Scan() {
		var record struct {
			Kind          string `json:"kind"`
			JSON          string `json:"json"`
			Payload       string `json:"payload"`
			Width, Height int
			White         [4]int
			Black         [][4]int
			Frames        int `json:"frames"`
			MaxResumes    int `json:"max_resumes"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		switch record.Kind {
		case "snapshot":
			original = []byte(record.JSON)
		case "done":
			if record.Frames != len(images) || record.MaxResumes > 8 {
				t.Fatalf("unbounded/missing captures: %+v", record)
			}
		case "frame":
			frame, err := transport.Parse(record.Payload)
			if err != nil || frame.Index != len(images)+1 {
				t.Fatalf("Lua frame: %v", err)
			}
			img := image.NewRGBA(image.Rect(0, 0, record.Width, record.Height))
			draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{32, 53, 79, 255}}, image.Point{}, draw.Src)
			paint := func(rect [4]int, value color.Color) {
				draw.Draw(img, image.Rect(rect[0], rect[1], rect[0]+rect[2], rect[1]+rect[3]), &image.Uniform{C: value}, image.Point{}, draw.Src)
			}
			paint(record.White, color.White)
			for _, rect := range record.Black {
				paint(rect, color.Black)
			}
			var encoded bytes.Buffer
			if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 75}); err != nil {
				t.Fatal(err)
			}
			images = append(images, encoded.Bytes())
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(images) < 2 || len(original) < transport.ChunkBytes {
		t.Fatal("missing full snapshot fixture")
	}
	directory := t.TempDir()
	w := testWatcher(t, directory, nil)
	// Deliberately omit frame 1 and deliver the remaining screenshots backwards.
	for index := len(images) - 1; index > 0; index-- {
		writeFile(t, directory, fmt.Sprintf("frame-%02d.jpg", index+1), images[index])
	}
	await(t, w, func(s Status) bool { return s.Pending == 0 && s.Transport.Frames == uint64(len(images)-1) })
	if w.LatestSnapshot() != nil {
		t.Fatal("missing frame produced a partial request")
	}
	writeFile(t, directory, "frame-01.jpg", images[0])
	await(t, w, func(s Status) bool { return s.Transport.Completed == 1 && s.Pending == 0 })
	snapshot := w.LatestSnapshot()
	if snapshot == nil || snapshot.State != "complete" || !bytes.Equal(snapshot.Request, original) {
		t.Fatal("full Warrior snapshot did not survive JPG transport exactly")
	}
	request, failure := protocol.ReadRequest(bytes.NewReader(snapshot.Request))
	if failure != nil || len(request.Character.Talents) == 0 || len(request.Character.WeaponSkills) == 0 {
		t.Fatalf("missing actual Warrior inputs: %v", failure)
	}
	for index, data := range images {
		writeFile(t, directory, fmt.Sprintf("resend-%02d.jpg", index+1), data)
	}
	await(t, w, func(s Status) bool { return s.Pending == 0 && s.Transport.Duplicates >= uint64(len(images)) })
	if w.LatestSnapshot().Sequence != 1 || w.Status().Transport.Completed != 1 {
		t.Fatal("repeated captures created another logical snapshot")
	}
}
