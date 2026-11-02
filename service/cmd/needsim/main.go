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
  needsim serve [-listen 127.0.0.1:7331] [-allow-network [-allow-host NAMES]] [-no-engine] [-engine-cache <directory>] [-simulation-timeout 30s]
  needsim validate <request.json|->
  needsim engine build [-target linux/amd64|windows/amd64]
  needsim engine smoke
  needsim simulate [-timeout 30s] <worker-job.json|->
  needsim compare [-timeout 30s] <comparison.json|->
  needsim convert -rotation fury -preset fury-reference-v1|unbuffed-v1 [-engine-cache <directory>] <export.json|->
  needsim update [--check] [--rollback] [--repo OWNER/REPO --token TOKEN]
  needsim service token
  needsim service unit [-system -user NAME] [-allow-network [-allow-host NAMES]] [-listen ADDR]
  needsim version

serve exposes the dashboard, health, validation, simulations and comparisons on loopback.
validate checks an export and prints JSON; it does not run a simulation.
Use - to read a request from standard input.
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
	case "service":
		if len(args) > 1 && args[1] == "token" {
			return runServiceToken(args[2:], stdout, stderr)
		}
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
	queueSize := flags.Int("queue-size", httpapi.DefaultQueueSize, "comparisons that may wait behind the running one before new ones are refused")
	dataDir := flags.String("data-dir", store.DefaultDir(), "directory for the database of imports and results; one service owns it at a time")
	allowNetwork := flags.Bool("allow-network", false, "let other machines on your local network use the dashboard: -listen may then be a private IP or 0.0.0.0, and an access token is required")
	allowHost := flags.String("allow-host", "", "comma-separated host names (for example homeserver,homeserver.local) the service answers to over the network; IP addresses on your network always work")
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
	validate := validateListenAddress
	if *allowNetwork {
		validate = validateNetworkListenAddress
	}
	if err := validate(*address); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	networked := listensBeyondLoopback(*address)
	if *simulationTimeout < time.Millisecond || *simulationTimeout > worker.MaxTimeout {
		fmt.Fprintln(stderr, "simulation-timeout must be between 1ms and 1m")
		return 2
	}
	if *threads < 1 || *threads > worker.MaxThreads {
		fmt.Fprintf(stderr, "threads must be between 1 and %d\n", worker.MaxThreads)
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
	options := httpapi.Options{Context: ctx, Store: history, Running: &running, QueueSize: *queueSize}
	if networked {
		token, err := accessToken(*dataDir)
		if err != nil {
			fmt.Fprintln(stderr, "Cannot create the access token:", err)
			return 1
		}
		options.AccessToken, options.AllowedHosts = token, splitHosts(*allowHost)
	}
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
		runner, err := worker.New(ctx, worker.Config{CacheDir: *cache, Timeout: *simulationTimeout, Threads: *threads})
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
	if networked {
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		fmt.Fprintf(stdout, "Other machines on this network can use it. Open http://<this machine's IP or allowed name>:%s/?token=%s once on each browser.\n", port, options.AccessToken)
		fmt.Fprintln(stdout, "The connection is plain HTTP: anyone who can watch your network traffic can read the token. Do not expose this port to the internet.")
	}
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
