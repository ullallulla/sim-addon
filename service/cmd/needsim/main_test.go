package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"needsim/protocol"
)

func TestValidateCommand(t *testing.T) {
	data, err := os.ReadFile("../../../fixtures/warrior-request.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"../../../fixtures/warrior-request.v1.json", "-"} {
		t.Run(input, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run([]string{"validate", input}, bytes.NewReader(data), &stdout, &stderr)
			var result protocol.ValidationResult
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if code != 0 || !result.Valid || result.SimulationAvailable || stderr.Len() != 0 {
				t.Fatalf("exit %d; stdout %s; stderr %s", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestCommandFailuresAndHelp(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		input  string
		status int
		code   string
	}{
		{"bad JSON", []string{"validate", "-"}, "{", 1, "invalid_json"},
		{"future protocol", []string{"validate", "-"}, `{"protocol_version":2}`, 1, "unsupported_protocol_version"},
		{"missing file", []string{"validate", "../../../fixtures/does-not-exist.json"}, "", 1, "file_error"},
		{"missing path", []string{"validate"}, "", 2, ""},
		{"unknown command", []string{"unknown"}, "", 2, ""},
		{"nonloopback listener", []string{"serve", "-listen", "0.0.0.0:7331"}, "", 2, ""},
		{"extra serve arg", []string{"serve", "extra"}, "", 2, ""},
		{"serve help", []string{"serve", "-h"}, "", 0, ""},
		{"help", []string{"help"}, "", 0, ""},
		{"no command", nil, "", 0, ""},
		{"version", []string{"version"}, "", 0, ""},
		{"simulate help", []string{"simulate", "-h"}, "", 0, ""},
		{"compare help", []string{"compare", "-h"}, "", 0, ""},
		{"convert help", []string{"convert", "-h"}, "", 0, ""},
		{"convert missing choices", []string{"convert", "-"}, "", 2, ""},
		{"convert missing preset", []string{"convert", "-rotation", "fury", "-"}, "", 2, ""},
		{"convert invalid JSON", []string{"convert", "-rotation", "fury", "-preset", "unbuffed-v1", "-"}, "{", 1, "invalid_json"},
		{"convert missing file", []string{"convert", "-rotation", "fury", "-preset", "unbuffed-v1", "does-not-exist.json"}, "", 1, "file_error"},
		{"compare missing path", []string{"compare"}, "", 2, ""},
		{"compare invalid timeout", []string{"compare", "-timeout", "2m", "-"}, "", 2, ""},
		{"compare invalid JSON", []string{"compare", "-"}, "{", 1, "invalid_json"},
		{"compare missing file", []string{"compare", "../../../worker/fixtures/missing.json"}, "", 1, "file_error"},
		{"compare missing baseline", []string{"compare", "-"}, `{"comparison_version":1,"request_id":"test","candidate":{"slot":"chest","item_id":12618}}`, 1, "invalid_simulation_request"},
		{"simulate missing path", []string{"simulate"}, "", 2, ""},
		{"simulate invalid timeout", []string{"simulate", "-timeout", "2m", "-"}, "", 2, ""},
		{"simulate invalid JSON", []string{"simulate", "-"}, "{", 1, "invalid_json"},
		{"simulate missing file", []string{"simulate", "../../../worker/fixtures/missing.json"}, "", 1, "file_error"},
		{"serve invalid simulation timeout", []string{"serve", "-simulation-timeout", "2m"}, "", 2, ""},
		{"serve invalid screenshot workers", []string{"serve", "-screenshot-workers", "0"}, "", 2, ""},
		{"serve too many screenshot workers", []string{"serve", "-screenshot-workers", "5"}, "", 2, ""},
		{"serve missing screenshot directory", []string{"serve", "-screenshots-dir", "../../../fixtures/does-not-exist"}, "", 2, ""},
		{"engine help", []string{"engine", "help"}, "", 0, ""},
		{"engine build help", []string{"engine", "build", "-h"}, "", 0, ""},
		{"unknown engine command", []string{"engine", "unknown"}, "", 2, ""},
		{"invalid engine timeout", []string{"engine", "build", "-timeout", "0s"}, "", 2, ""},
		{"unsupported engine target", []string{"engine", "build", "-target", "unknown/arch"}, "", 1, "engine_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tt.args, strings.NewReader(tt.input), &stdout, &stderr)
			if code != tt.status {
				t.Fatalf("want exit %d, got %d; stderr %s", tt.status, code, stderr.String())
			}
			if tt.code != "" {
				var result protocol.ErrorResponse
				if err := json.Unmarshal(stderr.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Error == nil || result.Error.Code != tt.code || stdout.Len() != 0 {
					t.Fatalf("unexpected error: %s", stderr.String())
				}
			}
		})
	}
}

func TestListenAddresses(t *testing.T) {
	for _, address := range []string{"127.0.0.1:7331", "127.0.0.1:0", "[::1]:7331"} {
		if err := validateListenAddress(address); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
	for _, address := range []string{":7331", "0.0.0.0:7331", "[::]:7331", "192.168.1.1:7331", "localhost:7331", "127.0.0.1", "127.0.0.1:65536", "127.0.0.1:-1", "127.0.0.1:http"} {
		if err := validateListenAddress(address); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
}
