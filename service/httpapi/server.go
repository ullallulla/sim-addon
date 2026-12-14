// Package httpapi serves the local dashboard, validation, and native simulation.
package httpapi

import (
	"context"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"needsim/dashboard"
	"needsim/protocol"
	"needsim/service/store"
	"needsim/worker"
	"needsim/worker/fixtures"
)

type Simulator interface {
	Info() worker.Info
	Run(context.Context, *worker.Job) (*worker.Result, *protocol.Error)
	// ComparisonFromExport runs every check on an addon export without queueing it.
	ComparisonFromExport(*protocol.Request, worker.ExportSettings) (*worker.PlacementComparison, *protocol.Error)
	// BaselineFromExport prepares a single-character simulation job from an export without a dropped item.
	BaselineFromExport(*protocol.Request, worker.ExportSettings) (*worker.BaselineJob, *protocol.Error)
	// BuildCharacterExport synthesizes a valid export from an upstream reference spec and custom choices.
	BuildCharacterExport(*worker.CharacterBuildRequest) (*worker.CharacterBuildResponse, *protocol.Error)
	// Compare serves the chest-only version 1 comparison; ComparePlacements the version 2 one.
	Compare(context.Context, *worker.Comparison) (*worker.ComparisonResult, *protocol.Error)
	ComparePlacements(context.Context, *worker.PlacementComparison) (*worker.PlacementResult, *protocol.Error)
	// ConsumableChoices lists the engine's consumables by slot, for the dashboard's chooser.
	ConsumableChoices() ([]worker.ConsumableSlot, []worker.ConsumableOption, *protocol.Error)
	// Gear Optimizer catalog, inspection, estimation and bulk simulation.
	SearchItems(worker.ItemSearchFilter) ([]worker.CatalogItemView, *protocol.Error)
	ItemEnchants(string, int) ([]worker.CatalogEnchantView, *protocol.Error)
	ItemTooltip(itemID, enchantID, randomSuffixID int) (*worker.ItemTooltip, *protocol.Error)
	InspectExport(*protocol.Request) (*worker.ExportInspection, *protocol.Error)
	EstimateBulk(context.Context, *worker.BulkRequest) (*worker.BulkEstimate, *protocol.Error)
	ValidateBulk(context.Context, *worker.BulkRequest) (*worker.BulkEstimate, *protocol.Error)
	RunBulk(context.Context, *worker.BulkRequest, func(worker.BulkProgress)) (*worker.BulkResult, *protocol.Error)
}

// UpdateStatus is what the service knows about newer releases. Nothing is ever installed by the service: the person
// runs `needsim update` with the service stopped.
type UpdateStatus struct {
	Configured bool       `json:"configured"`
	Checking   bool       `json:"checking"`
	Current    string     `json:"current"`
	Available  string     `json:"available,omitempty"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// UpdateChecker reports on, and can refresh, the update status.
type UpdateChecker interface {
	Status() UpdateStatus
	// CheckNow checks once and returns the new status.
	CheckNow(context.Context) UpdateStatus
}

// Status is the dashboard's status panel.
type Status struct {
	Version string        `json:"version"`
	Engine  *EngineState  `json:"engine"`
	Update  *UpdateStatus `json:"update,omitempty"`
}

type EngineState struct {
	Ready    bool            `json:"ready"`
	Revision string          `json:"revision,omitempty"`
	Error    *protocol.Error `json:"error,omitempty"`
}

type Options struct {
	// Update, if set, adds the update state to the status panel.
	Update      UpdateChecker
	Worker      Simulator
	WorkerError *protocol.Error
	// Context owns asynchronous jobs; cancel it when the service stops.
	Context context.Context
	// Store keeps jobs, results and import identities across restarts. Nil means
	// a private in-memory store, which is lost when the handler is.
	Store *store.Store
	// QueueSize is how many comparisons may wait behind the running one; zero
	// means DefaultQueueSize. A further submission is refused with worker_busy.
	QueueSize int
	// Running, if set, counts running job goroutines so the caller can wait for
	// them to record their final state before closing the store.
	Running *sync.WaitGroup
	// CacheDir optionally persists fetched item icons and tooltips across restarts.
	CacheDir string
	// DisableRemoteItems skips remote Wowhead icon/tooltip lookups (useful in offline tests).
	DisableRemoteItems bool
	// ItemAssetClient, WowheadTooltipBaseURL, and WowheadIconBaseURL let tests inject fake upstreams.
	ItemAssetClient       *http.Client
	WowheadTooltipBaseURL string
	WowheadIconBaseURL    string
}

const requestReadTimeout = 15 * time.Second

// maxHeaderBytes lets the request line carry the largest options an import accepts: percent-encoding can triple
// worker.MaxOptionsBytes, and the browser's own headers come on top. The service listens on loopback only.
const maxHeaderBytes = 4 * worker.MaxOptionsBytes

type Health struct {
	Status              string          `json:"status"`
	Service             string          `json:"service"`
	Version             string          `json:"version"`
	ProtocolVersions    []int           `json:"protocol_versions"`
	SimulationAvailable bool            `json:"simulation_available"`
	Worker              *worker.Info    `json:"worker,omitempty"`
	WorkerError         *protocol.Error `json:"worker_error,omitempty"`
}

func NewServer(address, version string, options Options) *http.Server {
	ctx := options.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	options.Context = ctx
	server := &http.Server{
		Addr: address, Handler: NewHandler(version, options),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       requestReadTimeout,
		// Allow body ingestion and the worker's full deadline before writing an error.
		WriteTimeout: requestReadTimeout + worker.MaxTimeout + 5*time.Second,
		IdleTimeout:  60 * time.Second, MaxHeaderBytes: maxHeaderBytes,
	}
	server.RegisterOnShutdown(cancel)
	return server
}

func NewHandler(version string, options Options) http.Handler {
	if options.Context == nil {
		options.Context = context.Background()
	}
	mux := http.NewServeMux()
	assets := http.FileServerFS(dashboard.Files)
	mux.Handle("GET /{$}", assets)
	mux.Handle("GET /dashboard.css", assets)
	mux.Handle("GET /dashboard.js", assets)
	registerGuide(mux)
	mux.HandleFunc("GET /api/v1/fixtures/warrior-chest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(fixtures.WarriorChest()))
	})
	// One gate covers every endpoint that starts native work, so a dashboard job
	// is never accepted and then fails because a direct request holds the worker.
	gate := make(workGate, 1)
	if options.Store == nil {
		memory, err := store.Open("")
		if err != nil {
			panic(err) // an in-memory database cannot fail to open
		}
		options.Store = memory
	}
	if options.Running == nil {
		options.Running = new(sync.WaitGroup)
	}
	if options.QueueSize <= 0 {
		options.QueueSize = DefaultQueueSize
	}
	jobs := &comparisonJobs{ctx: options.Context, options: options, gate: gate, store: options.Store, running: options.Running,
		queueSize: options.QueueSize, live: make(map[string]*jobRecord), wake: make(chan struct{}, 1)}
	jobs.recoverInterrupted()
	jobs.running.Add(1)
	go jobs.dispatch()
	jobs.register(mux)
	registerBulkCatalog(mux, options)
	registerCharacterBuilder(mux, options)
	registerItemAssets(mux, options)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for health checks.")
			return
		}
		health := Health{Status: "ok", Service: "needsim", Version: version,
			ProtocolVersions: []int{protocol.Version}, SimulationAvailable: options.Worker != nil, WorkerError: options.WorkerError}
		if options.Worker != nil {
			info := options.Worker.Info()
			health.Worker = &info
		}
		writeJSON(w, http.StatusOK, health)
	})
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for the status.")
			return
		}
		status := Status{Version: version, Engine: &EngineState{Error: options.WorkerError}}
		if options.Worker != nil {
			status.Engine.Ready, status.Engine.Revision = true, options.Worker.Info().EngineRevision
		}
		if options.Update != nil {
			update := options.Update.Status()
			status.Update = &update
		}
		writeJSON(w, http.StatusOK, status)
	})
	mux.HandleFunc("/api/v1/update/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST to check for updates.")
			return
		}
		if options.Update == nil {
			writeError(w, http.StatusNotFound, "updates_unavailable", "Update checks are turned off for this service.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		writeJSON(w, http.StatusOK, options.Update.CheckNow(ctx))
	})
	mux.HandleFunc("/api/v1/worker", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for worker information.")
			return
		}
		if options.Worker == nil {
			unavailable(w, options.WorkerError)
			return
		}
		writeJSON(w, http.StatusOK, options.Worker.Info())
	})
	mux.HandleFunc("/api/v1/run-options", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for the available fight and buff options.")
			return
		}
		if options.Worker == nil {
			unavailable(w, options.WorkerError)
			return
		}
		choices, failure := worker.RunOptionChoices(options.Worker.Info().EngineRevision)
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		if choices.ConsumableSlots, choices.Consumables, failure = options.Worker.ConsumableChoices(); failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, choices)
	})
	mux.HandleFunc("/api/v1/simulate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST with a native worker job.")
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
			return
		}
		if options.Worker == nil {
			unavailable(w, options.WorkerError)
			return
		}
		defer r.Body.Close()
		job, jobError := worker.ReadJob(r.Body)
		if jobError != nil {
			writeWorkerError(w, jobError)
			return
		}
		if !gate.tryAcquire() {
			writeWorkerError(w, errWorkerBusy)
			return
		}
		result, jobError := options.Worker.Run(r.Context(), job)
		gate.release() // before responding, so a client never sees a result while the gate is held
		if jobError != nil {
			writeWorkerError(w, jobError)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("/api/v1/validate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST to validate an export.")
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
			return
		}
		defer r.Body.Close()
		request, validationError := protocol.ReadRequest(r.Body)
		if validationError != nil {
			status := http.StatusUnprocessableEntity
			switch validationError.Code {
			case "invalid_json":
				status = http.StatusBadRequest
			case "request_too_large":
				status = http.StatusRequestEntityTooLarge
			}
			writeJSON(w, status, protocol.ErrorResponse{Error: validationError})
			return
		}
		writeJSON(w, http.StatusOK, protocol.Accepted(request))
	})
	// GET is the dashboard's rotation menu: every rotation, its presets and what they
	// need, from the spec registry. POST takes an export and returns the rotations its
	// class and talents point to, so the dashboard can select one. Neither needs an
	// engine or queues anything.
	mux.HandleFunc("/api/v1/rotations", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			groups, failure := worker.RotationMenu()
			if failure != nil {
				writeWorkerError(w, failure)
				return
			}
			writeJSON(w, http.StatusOK, struct {
				Groups []worker.MenuGroup `json:"groups"`
			}{groups})
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for the rotation menu, or POST with an addon export.")
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
			return
		}
		defer r.Body.Close()
		request, readError := protocol.ReadRequest(r.Body)
		if readError != nil {
			writeWorkerError(w, readError)
			return
		}
		suggestion, failure := worker.SuggestRotations(request)
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, suggestion)
	})
	mux.HandleFunc("/api/v1/talents/{class}", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for class talent trees.")
			return
		}
		trees, failure := worker.ClassTalentsFor(r.PathValue("class"))
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, trees)
	})
	mux.HandleFunc("/api/v1/compare", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST with an armor comparison request.")
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
			return
		}
		if options.Worker == nil {
			unavailable(w, options.WorkerError)
			return
		}
		defer r.Body.Close()
		request, comparisonError := worker.ReadComparison(r.Body)
		if comparisonError != nil {
			writeWorkerError(w, comparisonError)
			return
		}
		if !gate.tryAcquire() {
			writeWorkerError(w, errWorkerBusy)
			return
		}
		result, comparisonError := options.Worker.Compare(r.Context(), request)
		gate.release() // before responding, so a client never sees a result while the gate is held
		if comparisonError != nil {
			writeWorkerError(w, comparisonError)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "Endpoint not found.")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !isLocalHost(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden", "Host must be localhost or a loopback IP address.")
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			writeError(w, http.StatusForbidden, "forbidden", "Browser requests must use the service's own origin.")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			parsed, err := url.Parse(origin)
			if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Path != "" ||
				parsed.RawQuery != "" || parsed.Fragment != "" || !strings.EqualFold(parsed.Host, r.Host) {
				writeError(w, http.StatusForbidden, "forbidden", "Browser requests must use the service's own origin.")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// workGate admits one native simulation or comparison at a time.
type workGate chan struct{}

func (g workGate) tryAcquire() bool {
	select {
	case g <- struct{}{}:
		return true
	default:
		return false
	}
}

func (g workGate) release() { <-g }

var errWorkerBusy = &protocol.Error{Code: "worker_busy", Message: "One simulation or comparison is already running; retry after it finishes."}

func unavailable(w http.ResponseWriter, err *protocol.Error) {
	if err == nil {
		err = &protocol.Error{Code: "worker_unavailable", Message: "Build the native engine and restart the service to enable simulations."}
	}
	writeJSON(w, http.StatusServiceUnavailable, protocol.ErrorResponse{Error: err})
}

func writeWorkerError(w http.ResponseWriter, err *protocol.Error) {
	status := http.StatusUnprocessableEntity
	switch err.Code {
	case "invalid_json", "invalid_query":
		status = http.StatusBadRequest
	case "options_too_large":
		status = http.StatusRequestURITooLong
	case "request_too_large":
		status = http.StatusRequestEntityTooLarge
	case "import_conflict":
		status = http.StatusConflict
	case "worker_unavailable", "worker_busy":
		status = http.StatusServiceUnavailable
		if err.Code == "worker_busy" {
			w.Header().Set("Retry-After", "1")
		}
	case "simulation_timeout":
		status = http.StatusGatewayTimeout
	case "simulation_canceled":
		status = http.StatusRequestTimeout
	case "engine_process_failed", "engine_result_invalid", "comparison_result_invalid":
		status = http.StatusBadGateway
	case "worker_io_error":
		status = http.StatusInternalServerError
	}
	writeJSON(w, status, protocol.ErrorResponse{Error: err})
}

func isLocalHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, protocol.ErrorResponse{Error: &protocol.Error{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	// Values passed here contain only serializable response fields. A write
	// failure means the client disconnected. Accepted dashboard jobs continue.
	_ = json.NewEncoder(w).Encode(value)
}
