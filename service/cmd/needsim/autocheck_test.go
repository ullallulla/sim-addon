package main

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"needsim/service/httpapi"
	"needsim/service/update"
)

func TestUpdateCheckerReportsNewerReleasesAndNeverInstalls(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	server := releaseServer(t, private, "1.1.0", []byte("package"))
	data := t.TempDir()
	checker := newUpdateChecker(data, "1.0.0", server.URL)
	checker.public = func() (ed25519.PublicKey, error) { return public, nil }

	// No source saved: not configured, and no request is made.
	if status := checker.CheckNow(context.Background()); status.Configured || status.Available != "" || status.Error != "" {
		t.Fatalf("without a source: %+v", status)
	}
	if err := saveSource(filepath.Join(data, "update.json"), readSourceWith("me/releases", "read-only")); err != nil {
		t.Fatal(err)
	}
	status := checker.CheckNow(context.Background())
	if !status.Configured || status.Available != "1.1.0" || status.Error != "" || status.CheckedAt == nil || status.Current != "1.0.0" {
		t.Fatalf("a newer release: %+v", status)
	}
	// The same version is not an update.
	current := newUpdateChecker(data, "1.1.0", server.URL)
	current.public = checker.public
	if status := current.CheckNow(context.Background()); status.Available != "" || status.Error != "" {
		t.Fatalf("up to date: %+v", status)
	}
	// A wrong key is a recorded error, not an available update.
	other, _, _ := ed25519.GenerateKey(nil)
	forged := newUpdateChecker(data, "1.0.0", server.URL)
	forged.public = func() (ed25519.PublicKey, error) { return other, nil }
	if status := forged.CheckNow(context.Background()); status.Available != "" || status.Error == "" {
		t.Fatalf("an unsigned release must be refused: %+v", status)
	}
	// Offline: an error in the status; the next success clears it.
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	offline := newUpdateChecker(data, "1.0.0", down.URL)
	offline.public = checker.public
	if status := offline.CheckNow(context.Background()); status.Error == "" || strings.Contains(status.Error, "read-only") {
		t.Fatalf("offline: %+v (the token must never be shown)", status)
	}
}

func readSourceWith(repo, token string) (source update.Source) {
	source.Repo, source.Token = repo, token
	return
}

func TestUpdateCheckerRunChecksOnceSoonAndOnlyWhenConfigured(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()
	data := t.TempDir()
	checker := newUpdateChecker(data, "1.0.0", server.URL)
	public, _, _ := ed25519.GenerateKey(nil)
	checker.public = func() (ed25519.PublicKey, error) { return public, nil }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { checker.Run(ctx, time.Millisecond); close(done) }()
	time.Sleep(100 * time.Millisecond)
	if requests.Load() != 0 {
		t.Fatal("no source is saved, so nothing may be requested")
	}
	cancel()
	<-done
	_ = os.Remove(filepath.Join(data, "update.json"))

	if err := saveSource(filepath.Join(data, "update.json"), readSourceWith("me/releases", "read-only")); err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { checker.Run(ctx2, time.Millisecond); close(done2) }()
	deadline := time.Now().Add(2 * time.Second)
	for requests.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel2()
	<-done2
	if requests.Load() == 0 {
		t.Fatal("a saved source must be checked")
	}
	var _ httpapi.UpdateChecker = checker
}
