package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"needsim/protocol"
	"needsim/worker/engine"
)

func runEngine(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Usage: needsim engine <build|smoke> [-target linux/amd64|windows/amd64] [-cache-dir .cache/engines] [-timeout 15m]")
		return 0
	}
	if args[0] != "build" && args[0] != "smoke" {
		fmt.Fprintln(stderr, "Unknown engine command. Use engine build or engine smoke.")
		return 2
	}
	flags := flag.NewFlagSet("engine "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	target := flags.String("target", runtime.GOOS+"/"+runtime.GOARCH, "native engine target: linux/amd64 or windows/amd64")
	cache := flags.String("cache-dir", engine.DefaultCacheDir, "engine source, tool, and artifact cache")
	timeout := flags.Duration("timeout", 15*time.Minute, "maximum build or smoke duration")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || *timeout <= 0 {
		fmt.Fprintln(stderr, "Engine commands take no positional arguments and require a positive timeout.")
		return 2
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, *timeout)
	defer cancel()
	options := engine.BuildOptions{CacheDir: *cache, Target: *target}
	var value any
	var err error
	if args[0] == "build" {
		value, err = engine.Build(ctx, options, stderr)
	} else {
		value, err = engine.Smoke(ctx, options, stderr)
	}
	if err != nil {
		_ = protocol.WriteError(json.NewEncoder(stderr), &protocol.Error{Code: "engine_error", Message: err.Error()})
		return 1
	}
	if err := json.NewEncoder(stdout).Encode(value); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
