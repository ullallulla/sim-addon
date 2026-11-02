package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestServiceUnitIsPrintedNotInstalled(t *testing.T) {
	run := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		code := runService(args, &out, &errs)
		return code, out.String(), errs.String()
	}
	code, out, errs := run("unit", "-exe", "/opt/needsim/needsim")
	if code != 0 || !strings.Contains(out, "ExecStart=/opt/needsim/needsim serve -listen 127.0.0.1:7331") || !strings.Contains(out, "WantedBy=default.target") || strings.Contains(out, "User=") || !strings.Contains(errs, "enable-linger") {
		t.Fatalf("user unit: %d\n%s\n%s", code, out, errs)
	}
	code, out, _ = run("unit", "-system", "-user", "sim", "-exe", "/opt/needsim/needsim")
	if code != 0 || !strings.Contains(out, "User=sim\n") || !strings.Contains(out, "WantedBy=multi-user.target") {
		t.Fatalf("system unit: %d\n%s", code, out)
	}
	for _, bad := range [][]string{
		{"unit", "-system", "-exe", "/opt/needsim"},               // no account
		{"unit", "-user", "sim", "-exe", "/opt/needsim"},          // user without system
		{"unit", "-exe", "relative/needsim"},                      // not absolute
		{"unit", "-exe", "/opt/my needsim/needsim"},               // space
		{"unit", "-exe", "/opt/needsim", "-listen", "0.0.0.0:80"}, // not loopback
		{},
	} {
		if code, out, _ := run(bad...); code == 0 || out != "" {
			t.Errorf("%v must be refused without output: %d %q", bad, code, out)
		}
	}
}

func TestNetworkAccessNeedsAPrivateAddressAndWritesIntoTheUnit(t *testing.T) {
	for _, ok := range []string{"192.168.1.10:7331", "0.0.0.0:7331", "10.0.0.2:80", "127.0.0.1:7331"} {
		if err := validateNetworkListenAddress(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"8.8.8.8:7331", "example.com:7331", "192.168.1.10", "192.168.1.10:99999"} {
		if validateNetworkListenAddress(bad) == nil {
			t.Errorf("%s must be refused", bad)
		}
	}
	if validateListenAddress("0.0.0.0:7331") == nil {
		t.Fatal("without -allow-network only loopback is accepted")
	}
	var out, errs bytes.Buffer
	code := runService([]string{"unit", "-allow-network", "-allow-host", "homeserver,homeserver.local", "-listen", "0.0.0.0:7331", "-exe", "/opt/needsim/needsim"}, &out, &errs)
	if code != 0 || !strings.Contains(out.String(), "ExecStart=/opt/needsim/needsim serve -allow-network -allow-host homeserver,homeserver.local -listen 0.0.0.0:7331") || !strings.Contains(errs.String(), "service token") {
		t.Fatalf("%d\n%s\n%s", code, out.String(), errs.String())
	}
	if code := runService([]string{"unit", "-listen", "0.0.0.0:7331", "-exe", "/opt/needsim/needsim"}, &out, &errs); code == 0 {
		t.Fatal("a network address needs -allow-network")
	}
}

func TestAccessTokenIsCreatedOnceAndPrivate(t *testing.T) {
	dir := t.TempDir()
	first, err := accessToken(dir)
	if err != nil || len(first) < 32 {
		t.Fatalf("%q %v", first, err)
	}
	if second, _ := accessToken(dir); second != first {
		t.Fatal("the token must survive restarts")
	}
	if info, err := os.Stat(filepath.Join(dir, "access-token")); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("the token file must be private: %v %v", info, err)
	}
	var out, errs bytes.Buffer
	if code := runServiceToken([]string{"-data-dir", dir}, &out, &errs); code != 0 || strings.TrimSpace(out.String()) != first {
		t.Fatalf("%d %q", code, out.String())
	}
}
