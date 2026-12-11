package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectAddonFilesAndBuildAddonZipUseCleanSlashPaths(t *testing.T) {
	dir := t.TempDir()
	addonDir := filepath.Join(dir, "addon", "NeedSim")
	if err := os.MkdirAll(filepath.Join(addonDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(addonDir, "NeedSim.toc"), []byte("## Title: NeedSim\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(addonDir, "sub", "helper.lua"), []byte("return 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	collected, err := collectAddonFiles(addonDir)
	if err != nil {
		t.Fatal(err)
	}
	if string(collected["NeedSim.toc"]) != "## Title: NeedSim\n" || string(collected["sub/helper.lua"]) != "return 1\n" {
		t.Fatalf("unexpected collected addon files: %v", collected)
	}
	for rel := range collected {
		if strings.ContainsRune(rel, '\\') || strings.HasPrefix(rel, "addon") {
			t.Fatalf("unsafe or duplicated addon relative path: %q", rel)
		}
	}

	outDir := filepath.Join(dir, "dist")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	name, size, err := buildAddonZip("0.1.0", outDir, addonDir)
	if err != nil {
		t.Fatal(err)
	}
	if name != "NeedSim-addon-0.1.0.zip" || size <= 0 {
		t.Fatalf("unexpected addon zip: %q (%d)", name, size)
	}
	reader, err := zip.OpenReader(filepath.Join(outDir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got := map[string]bool{}
	for _, f := range reader.File {
		got[f.Name] = true
	}
	if !got["NeedSim/NeedSim.toc"] || !got["NeedSim/sub/helper.lua"] || len(got) != 2 {
		t.Fatalf("unexpected addon zip entries: %v", got)
	}
}

func TestWriteZipSetsExecuteBitsForAllLinuxBinaries(t *testing.T) {
	out := filepath.Join(t.TempDir(), "pkg.zip")
	_, _, err := writeZip(out, map[string][]byte{
		"root/needsim":                                   []byte("a"),
		"root/engines/forever/rev/build/linux-amd64/wowsimcli":    []byte("b"),
		"root/engines/forever/rev/build/linux-amd64/needsim-bulk": []byte("c"),
		"root/VERSION":                                   []byte("0.1.0\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	modes := map[string]os.FileMode{}
	for _, f := range reader.File {
		modes[f.Name] = f.Mode().Perm()
	}
	for _, exe := range []string{
		"root/needsim",
		"root/engines/forever/rev/build/linux-amd64/wowsimcli",
		"root/engines/forever/rev/build/linux-amd64/needsim-bulk",
	} {
		if modes[exe] != 0o755 {
			t.Errorf("%s mode = %#o; want 0755", exe, modes[exe])
		}
	}
	if modes["root/VERSION"] != 0o644 {
		t.Errorf("VERSION mode = %#o; want 0644", modes["root/VERSION"])
	}
}
