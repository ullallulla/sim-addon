package httpapi

import (
	"encoding/json"
	"mime"
	"net/http"

	"needsim/protocol"
	"needsim/worker"
)

func registerCharacterBuilder(mux *http.ServeMux, options Options) {
	mux.HandleFunc("/api/v1/character-builder", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for character builder metadata.")
			return
		}
		meta, failure := worker.CharacterBuilderMetadata()
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, meta)
	})

	mux.HandleFunc("/api/v1/character-builder/export", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST to build a character export.")
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
			return
		}
		defer r.Body.Close()
		req, readErr := worker.ReadCharacterBuildRequest(r.Body)
		if readErr != nil {
			writeWorkerError(w, readErr)
			return
		}
		var built *worker.CharacterBuildResponse
		var failure *protocol.Error
		if options.Worker != nil {
			built, failure = options.Worker.BuildCharacterExport(req)
		} else {
			built, failure = worker.BuildCharacterExportOffline(req)
		}
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, built)
	})
}

// simulateExport queues a single-character baseline simulation job (no dropped item needed),
// using the same rotation, preset, and options query parameters as /api/v1/imports.
func (jobs *comparisonJobs) simulateExport(w http.ResponseWriter, r *http.Request) {
	if !jobMethod(w, r, http.MethodPost) {
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	if jobs.options.Worker == nil {
		unavailable(w, jobs.options.WorkerError)
		return
	}
	settings, queryError := importSettings(r)
	if queryError != nil {
		writeWorkerError(w, queryError)
		return
	}
	if settings.Options != nil {
		normalized, failure := settings.Options.Normalize(jobs.options.Worker.Info().EngineRevision)
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		settings.Options = normalized
	}
	defer r.Body.Close()
	request, readError := protocol.ReadRequest(r.Body)
	if readError != nil {
		writeWorkerError(w, readError)
		return
	}
	fp, err := fingerprint(request, settings)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "import_failed", "Could not fingerprint the export.")
		return
	}
	baseline, prepareError := jobs.options.Worker.BaselineFromExport(request, settings)
	if prepareError != nil {
		writeWorkerError(w, prepareError)
		return
	}
	if r.Context().Err() != nil || jobs.ctx.Err() != nil {
		writeError(w, http.StatusRequestTimeout, "simulation_canceled", "The request or service is shutting down.")
		return
	}
	engineInfo := jobs.options.Worker.Info()
	info := &ImportInfo{
		SessionID:       request.SessionID,
		RequestID:       request.RequestID,
		CharacterID:     request.Character.ID,
		CapturedAt:      request.CapturedAt,
		CandidateItemID: 0,
		Rotation:        settings.Rotation,
		Preset:          settings.Preset,
		Options:         settings.Options,
		Fingerprint:     fp,
		AdapterVersion:  worker.AdapterVersion,
		EngineRevision:  engineInfo.EngineRevision,
		EngineSHA256:    engineInfo.EngineSHA256,
		Example:         isExample(request),
	}
	exportJSON, _ := json.Marshal(request)
	jobs.mu.Lock()
	job, _, busy := jobs.enqueueLocked(jobWork{baseline: baseline}, info, nil, persistence{export: exportJSON})
	jobs.mu.Unlock()
	if busy != nil {
		writeWorkerError(w, busy)
		return
	}
	w.Header().Set("Location", "/api/v1/comparison-jobs/"+job.ID+"/events")
	writeJSON(w, http.StatusAccepted, ImportResponse{Job: job, Duplicate: false})
}
