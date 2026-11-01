package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"

	"needsim/protocol"
	"needsim/worker"
)

// maxRetainedImports bounds the in-memory identity table. When full, the oldest
// (always finished) identity is forgotten, so resubmitting it starts a new job.
const maxRetainedImports = 32

type importKey struct{ session, request string }

type importEntry struct {
	fingerprint string
	record      *jobRecord
}

// ImportInfo is the identity a job retains: which export, settings and engine
// produced it. Fingerprint is a SHA-256 of the canonical export plus settings.
type ImportInfo struct {
	SessionID       string `json:"session_id"`
	RequestID       string `json:"request_id"`
	CharacterID     string `json:"character_id"`
	CapturedAt      string `json:"captured_at"`
	CandidateItemID int    `json:"candidate_item_id"`
	Rotation        string `json:"rotation"`
	Preset          string `json:"preset"`
	Fingerprint     string `json:"fingerprint"`
	AdapterVersion  int    `json:"adapter_version"`
	EngineRevision  string `json:"engine_revision"`
	EngineSHA256    string `json:"engine_sha256"`
}

// ImportResponse is returned for new (202) and duplicate (200) submissions. A
// duplicate of a finished job carries its snapshot and result; only the latest
// job has a progress stream.
type ImportResponse struct {
	Job       ComparisonJob `json:"job"`
	Duplicate bool          `json:"duplicate"`
}

// fingerprint hashes the typed request, not the pasted bytes: browsers turn CRLF
// into LF in a textarea, and the same export must stay the same export.
func fingerprint(request *protocol.Request, settings worker.ExportSettings) (string, error) {
	canonical, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	digest.Write(canonical)
	digest.Write([]byte{0})
	digest.Write([]byte(settings.Rotation))
	digest.Write([]byte{0})
	digest.Write([]byte(settings.Preset))
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func importSettings(r *http.Request) (worker.ExportSettings, bool) {
	var settings worker.ExportSettings
	for name, values := range r.URL.Query() {
		if len(values) != 1 {
			return settings, false
		}
		switch name {
		case "rotation":
			settings.Rotation = values[0]
		case "preset":
			settings.Preset = values[0]
		default:
			return settings, false
		}
	}
	return settings, true
}

// importExport turns one complete addon export into a comparison job. Unlike
// /api/v1/validate it queues work; unlike the fixture endpoint it deduplicates by
// session and request ID. Refusals (unsupported input, no worker, busy) record
// nothing, so the same export can be submitted again.
func (jobs *comparisonJobs) importExport(w http.ResponseWriter, r *http.Request) {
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
	settings, ok := importSettings(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_query", "Use one rotation and one preset query parameter, and nothing else.")
		return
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
	// Every unsupported-input check runs before anything is recorded or queued.
	comparison, prepareError := jobs.options.Worker.ComparisonFromExport(request, settings)
	if prepareError != nil {
		writeWorkerError(w, prepareError)
		return
	}
	if r.Context().Err() != nil || jobs.ctx.Err() != nil {
		writeError(w, http.StatusRequestTimeout, "simulation_canceled", "The request or service is shutting down.")
		return
	}
	engine := jobs.options.Worker.Info()
	key := importKey{request.SessionID, request.RequestID}
	info := &ImportInfo{SessionID: request.SessionID, RequestID: request.RequestID, CharacterID: request.Character.ID,
		CapturedAt: request.CapturedAt, CandidateItemID: request.Candidate.Item.ID, Rotation: settings.Rotation, Preset: settings.Preset,
		Fingerprint: fp, AdapterVersion: worker.AdapterVersion, EngineRevision: engine.EngineRevision, EngineSHA256: engine.EngineSHA256}

	jobs.mu.Lock()
	// Identity is checked before the busy rule, so a duplicate of the running job
	// is answered with that job rather than refused.
	if existing, found := jobs.imports[key]; found {
		snapshot := existing.record.events[len(existing.record.events)-1]
		jobs.mu.Unlock()
		if existing.fingerprint != fp {
			writeWorkerError(w, &protocol.Error{Code: "import_conflict", Message: "A different export or different settings were already imported with this session and request ID. " +
				"Click Sim again in WoW for a new request."})
			return
		}
		if !snapshot.terminal() {
			w.Header().Set("Location", "/api/v1/comparison-jobs/"+snapshot.ID+"/events")
		}
		writeJSON(w, http.StatusOK, ImportResponse{Job: snapshot, Duplicate: true})
		return
	}
	job, busy := jobs.enqueueLocked(jobWork{placements: comparison}, info)
	if busy == nil {
		if jobs.imports == nil {
			jobs.imports = make(map[importKey]*importEntry)
		}
		jobs.imports[key] = &importEntry{fingerprint: fp, record: jobs.latest}
		jobs.importOrder = append(jobs.importOrder, key)
		for len(jobs.importOrder) > maxRetainedImports {
			delete(jobs.imports, jobs.importOrder[0])
			jobs.importOrder = jobs.importOrder[1:]
		}
	}
	jobs.mu.Unlock()
	if busy != nil {
		writeWorkerError(w, busy)
		return
	}
	w.Header().Set("Location", "/api/v1/comparison-jobs/"+job.ID+"/events")
	writeJSON(w, http.StatusAccepted, ImportResponse{Job: job, Duplicate: false})
}
