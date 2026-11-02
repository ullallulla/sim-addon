package main

import (
	"bytes"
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
