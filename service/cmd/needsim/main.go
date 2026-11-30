package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"needsim/protocol"
	"needsim/service/httpapi"
	"needsim/service/store"
	"needsim/service/update"
	"needsim/worker"
	"needsim/worker/engine"
)

var version = "dev"

const usage = `NeedSim local service

Usage:
  needsim serve [-listen 127.0.0.1:7331] [-data-dir <directory>] [-engine-cache <directory>] [-no-engine]
                [-simulation-timeout 30s] [-threads 2] [-bulk-timeout 30m] [-bulk-threads 0] [-bulk-max-combinations 500000]
                [-queue-size 8] [-no-update-check]
  needsim validate <request.json|->
  needsim engine build|smoke [-target linux/amd64|windows/amd64] [-cache-dir <directory>] [-timeout 15m]
  needsim simulate [-timeout 30s] [-engine-cache <directory>] [-data-dir <directory>] <worker-job.json|->
  needsim compare [-timeout 30s] [-engine-cache <directory>] [-data-dir <directory>] <comparison.json|->
  needsim bulk [-timeout 30m] [-threads 0] [-max-combinations 500000] [-engine-cache <directory>] [-data-dir <directory>] <bulk-request.json|->
  needsim convert -rotation <rotation> -preset <rotation>-reference-v1|unbuffed-v1 [-engine-cache <directory>] <export.json|->
  needsim update [-check] [-rollback] [-repo OWNER/REPO -token TOKEN] [-data-dir <directory>]
  needsim service unit [-system -user NAME] [-listen 127.0.0.1:7331] [-exe PATH]
  needsim release keygen [-out <private key file>]
  needsim version

serve exposes the dashboard, health, validation, simulations and comparisons on loopback.
validate checks an export and prints JSON; it does not run a simulation.
convert takes a rotation such as fury, arms, combat or frost (the dashboard lists them all).
Use - to read a request from standard input. Run a command with -h for its flags.
`

func main() {
	launchActiveVersion()
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stdout, usage)
		return 0
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "version":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "version takes no arguments")
			return 2
		}
		fmt.Fprintln(stdout, version)
		return 0
	case "validate":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "Usage: needsim validate <request.json|->")
			return 2
		}
		reader := stdin
		if args[1] != "-" {
			file, err := os.Open(args[1])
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
		if err := json.NewEncoder(stdout).Encode(protocol.Accepted(request)); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	case "serve":
		return serve(args[1:], stdout, stderr)
	case "update":
		return runUpdate(args[1:], stdout, stderr)
	case "release":
		return runRelease(args[1:], stdout, stderr)
	case "engine":
		return runEngine(args[1:], stdout, stderr)
	case "simulate":
		return runSimulate(args[1:], stdin, stdout, stderr)
	case "compare":
		return runWorkerOperation("compare", args[1:], stdin, stdout, stderr)
	case "bulk":
		return runBulkCLI(args[1:], stdin, stdout, stderr)
	case "service":
		return runService(args[1:], stdout, stderr)
	case "convert":
		return runConvert(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "Unknown command %q. Run needsim help.\n", args[0])
		return 2
	}
}

func serve(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	address := flags.String("listen", "127.0.0.1:7331", "loopback IP address and port")
	cache := flags.String("engine-cache", engine.InstalledCacheDir(), "cache containing the built native engine (default: the engines folder next to the executable, else .cache/engines)")
	simulationTimeout := flags.Duration("simulation-timeout", worker.DefaultTimeout, "total simulation/comparison execution deadline (1ms–1m)")
	noEngine := flags.Bool("no-engine", false, "run export validation without connecting a worker")
	threads := flags.Int("threads", worker.DefaultThreads, fmt.Sprintf("CPU threads one simulation may use (1–%d)", worker.MaxThreads))
	bulkTimeout := flags.Duration("bulk-timeout", worker.DefaultBulkTimeout, "Gear Optimizer execution deadline (1ms–2h)")
	bulkThreads := flags.Int("bulk-threads", 0, fmt.Sprintf("CPU threads a Gear Optimizer run may use (0 = auto, or 1–%d)", worker.MaxThreads))
	bulkMaxCombinations := flags.Int("bulk-max-combinations", worker.DefaultBulkMaxCombinations, "maximum gear combinations in one Gear Optimizer run")
	queueSize := flags.Int("queue-size", httpapi.DefaultQueueSize, "comparisons that may wait behind the running one before new ones are refused")
	dataDir := flags.String("data-dir", store.DefaultDir(), "directory for the database of imports and results and the newest run folders; one service owns it at a time")
	noUpdateCheck := flags.Bool("no-update-check", false, "never look for newer releases (a daily check runs only when an update source is saved)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintln(stderr, "serve takes no positional arguments")
		return 2
	}
	if err := validateListenAddress(*address); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *simulationTimeout < time.Millisecond || *simulationTimeout > worker.MaxTimeout {
		fmt.Fprintln(stderr, "simulation-timeout must be between 1ms and 1m")
		return 2
	}
	if *threads < 1 || *threads > worker.MaxThreads {
		fmt.Fprintf(stderr, "threads must be between 1 and %d\n", worker.MaxThreads)
		return 2
	}
	if *bulkTimeout < time.Millisecond || *bulkTimeout > worker.MaxBulkTimeout {
		fmt.Fprintln(stderr, "bulk-timeout must be between 1ms and 2h")
		return 2
	}
	if *bulkThreads < 0 || *bulkThreads > worker.MaxThreads {
		fmt.Fprintf(stderr, "bulk-threads must be between 0 and %d\n", worker.MaxThreads)
		return 2
	}
	if *bulkMaxCombinations < 1 {
		fmt.Fprintln(stderr, "bulk-max-combinations must be at least 1")
		return 2
	}
	if *queueSize < 1 || *queueSize > 1000 {
		fmt.Fprintln(stderr, "queue-size must be between 1 and 1000")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	history, err := store.Open(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, "Cannot open the data directory:", err)
		return 1
	}
	var running sync.WaitGroup
	// Jobs record their final state when the service stops, so wait for them before
	// the database closes. Deferred first, it runs last.
	defer history.Close()
	defer waitFor(&running, 10*time.Second)
	options := httpapi.Options{Context: ctx, Store: history, Running: &running, QueueSize: *queueSize, CacheDir: *dataDir}
	if !*noUpdateCheck {
		running := version
		if environment, err := realUpdateEnvironment(); err == nil {
			running = installedVersion(update.FindInstall(environment.executable))
		}
		checker := newUpdateChecker(*dataDir, running, "")
		options.Update = checker
		go checker.Run(ctx, 10*time.Second)
	}
	if !*noEngine {
		runner, err := worker.New(ctx, worker.Config{
			CacheDir:            *cache,
			Timeout:             *simulationTimeout,
			Threads:             *threads,
			BulkTimeout:         *bulkTimeout,
			BulkThreads:         *bulkThreads,
			BulkMaxCombinations: *bulkMaxCombinations,
			ArtifactsDir:        *dataDir,
		})
		if err != nil {
			options.WorkerError = err
			fmt.Fprintln(stderr, "Simulation worker unavailable:", err.Message)
		} else {
			options.Worker = runner
		}
	}
	if ctx.Err() != nil {
		return 0
	}
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer listener.Close()
	server := httpapi.NewServer(*address, version, options)
	server.BaseContext = func(net.Listener) context.Context { return ctx }
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	state := "simulation worker unavailable"
	if options.Worker != nil {
		state = "worker ready: " + options.Worker.Info().EngineRevision
	}
	fmt.Fprintf(stdout, "NeedSim %s listening at http://%s (%s)\n", version, listener.Addr(), state)
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(stderr, err)
			return 1
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	return 0
}

// waitFor waits for the group, but not forever: a job that ignores cancellation
// must not keep the service from exiting.
func waitFor(group *sync.WaitGroup, limit time.Duration) {
	done := make(chan struct{})
	go func() { group.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

func validateListenAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("listen address must include a loopback IP and port: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("listen address must use a loopback IP such as 127.0.0.1 or [::1]")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 0 || number > 65535 {
		return fmt.Errorf("listen port must be an integer between 0 and 65535")
	}
	return nil
}
