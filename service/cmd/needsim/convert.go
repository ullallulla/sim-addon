package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"needsim/protocol"
	"needsim/worker"
	"needsim/worker/engine"
)

func runConvert(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("convert", flag.ContinueOnError)
	flags.SetOutput(stderr)
	cache := flags.String("engine-cache", engine.InstalledCacheDir(), "cache containing the built native engine")
	rotation := flags.String("rotation", "", "explicit rotation for the export's class, e.g. fury, arms, combat, frost, destro, retribution or protection (the dashboard lists them all; a wrong one is refused with the class's choices)")
	preset := flags.String("preset", "", "explicit preset: <rotation>-reference-v1, or unbuffed-v1 (every class but Rogue, whose reference includes its poisons)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 || *rotation == "" || *preset == "" {
		fmt.Fprintln(stderr, "Usage: needsim convert -rotation fury -preset fury-reference-v1|unbuffed-v1 [-engine-cache directory] <export.json|->")
		return 2
	}
	reader := stdin
	if flags.Arg(0) != "-" {
		file, err := os.Open(flags.Arg(0))
		if err != nil {
			_ = protocol.WriteError(json.NewEncoder(stderr), &protocol.Error{Code: "file_error", Message: err.Error()})
			return 1
		}
		defer file.Close()
		reader = file
	}
	request, err := protocol.ReadRequest(reader)
	if err != nil {
		_ = protocol.WriteError(json.NewEncoder(stderr), err)
		return 1
	}
	runner, err := worker.New(context.Background(), worker.Config{CacheDir: *cache})
	if err != nil {
		_ = protocol.WriteError(json.NewEncoder(stderr), err)
		return 1
	}
	job, err := runner.ConvertExport(request, worker.ExportSettings{Rotation: *rotation, Preset: *preset})
	if err != nil {
		_ = protocol.WriteError(json.NewEncoder(stderr), err)
		return 1
	}
	if err := json.NewEncoder(stdout).Encode(job); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
