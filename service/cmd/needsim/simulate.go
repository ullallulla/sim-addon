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
	"syscall"
	"time"

	"needsim/protocol"
	"needsim/service/store"
	"needsim/worker"
	"needsim/worker/engine"
)

func runSimulate(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runWorkerOperation("simulate", args, stdin, stdout, stderr)
}

func runWorkerOperation(operation string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(operation, flag.ContinueOnError)
	flags.SetOutput(stderr)
	cache := flags.String("engine-cache", engine.InstalledCacheDir(), "cache containing the built native engine")
	timeout := flags.Duration("timeout", worker.DefaultTimeout, "total execution deadline (1ms–1m)")
	dataDir := flags.String("data-dir", store.DefaultDir(), "data directory whose runs/ and comparisons/ folders keep the native inputs and results")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 || *timeout < time.Millisecond || *timeout > worker.MaxTimeout {
		fmt.Fprintf(stderr, "Usage: needsim %s [-engine-cache directory] [-data-dir directory] [-timeout 30s] <request.json|->\n", operation)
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
	var job *worker.Job
	var comparison *worker.Comparison
	var err *protocol.Error
	if operation == "compare" {
		comparison, err = worker.ReadComparison(reader)
	} else {
		job, err = worker.ReadJob(reader)
	}
	if err != nil {
		_ = protocol.WriteError(json.NewEncoder(stderr), err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runner, err := worker.New(ctx, worker.Config{CacheDir: *cache, Timeout: *timeout, ArtifactsDir: *dataDir})
	if err != nil {
		_ = protocol.WriteError(json.NewEncoder(stderr), err)
		return 1
	}
	var result any
	if operation == "compare" {
		result, err = runner.Compare(ctx, comparison)
	} else {
		result, err = runner.Run(ctx, job)
	}
	if err != nil {
		_ = protocol.WriteError(json.NewEncoder(stderr), err)
		return 1
	}
	if err := json.NewEncoder(stdout).Encode(result); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
