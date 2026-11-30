package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"strings"

	"needsim/protocol"
	"needsim/service/store"
	"needsim/worker"
)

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
	// Options are the fight and buff assumptions chosen for this run, if any.
	Options *worker.RunOptions `json:"options,omitempty"`
	// Example marks the dashboard's example export (a reference Warrior), so its result is never taken for the friend's own.
	Example        bool   `json:"example,omitempty"`
	Fingerprint    string `json:"fingerprint"`
	AdapterVersion int    `json:"adapter_version"`
	EngineRevision string `json:"engine_revision"`
	EngineSHA256   string `json:"engine_sha256"`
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
	if !settings.Options.IsZero() {
		// The options are normalized (sorted, deduplicated) before this, so equal choices hash equally.
		encoded, err := json.Marshal(settings.Options)
		if err != nil {
			return "", err
		}
		digest.Write([]byte{0})
		digest.Write(encoded)
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// errOptionsTooLarge refuses options beyond worker.MaxOptionsBytes with their own code, so the page can say what to
// change instead of reporting a malformed request.
var errOptionsTooLarge = &protocol.Error{Code: "options_too_large", Message: fmt.Sprintf(
	"The fight and buff options are larger than %d KiB. Remove some encounter targets, then import again.", worker.MaxOptionsBytes/1024)}

var errInvalidQuery = &protocol.Error{Code: "invalid_query", Message: "Use one rotation and one preset query parameter, " +
	"optionally one options parameter holding the fight and buff options as JSON, and nothing else."}

func importSettings(r *http.Request) (worker.ExportSettings, *protocol.Error) {
	var settings worker.ExportSettings
	for name, values := range r.URL.Query() {
		if len(values) != 1 {
			return settings, errInvalidQuery
		}
		switch name {
		case "rotation":
			settings.Rotation = values[0]
		case "preset":
			settings.Preset = values[0]
		case "options":
			if len(values[0]) > worker.MaxOptionsBytes {
				return settings, errOptionsTooLarge
			}
			decoder := json.NewDecoder(strings.NewReader(values[0]))
			decoder.DisallowUnknownFields()
			var options worker.RunOptions
			if decoder.Decode(&options) != nil || decoder.More() {
				return settings, errInvalidQuery
			}
			settings.Options = &options
		default:
			return settings, errInvalidQuery
		}
	}
	return settings, nil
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
	settings, queryError := importSettings(r)
	if queryError != nil {
		writeWorkerError(w, queryError)
		return
	}
	if settings.Options != nil {
		// Sorted and deduplicated, so the same choices always make the same identity.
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
	info := &ImportInfo{SessionID: request.SessionID, RequestID: request.RequestID, CharacterID: request.Character.ID,
		CapturedAt: request.CapturedAt, CandidateItemID: request.Candidate.Item.ID, Rotation: settings.Rotation, Preset: settings.Preset, Options: settings.Options,
		Fingerprint: fp, AdapterVersion: worker.AdapterVersion, EngineRevision: engine.EngineRevision, EngineSHA256: engine.EngineSHA256,
		Example: isExample(request)}

	exportJSON, _ := json.Marshal(request)
	key := store.ImportKey{Session: request.SessionID, Request: request.RequestID}
	jobs.mu.Lock()
	// The stored identity is checked before the busy rule, so a duplicate of the
	// running job is answered with that job rather than refused.
	existing, lookupErr := jobs.store.FindImport(r.Context(), key, fp, store.ExportDigest(exportJSON))
	if lookupErr != nil {
		jobs.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "store_error", "The import identity could not be read: "+lookupErr.Error())
		return
	}
	var job ComparisonJob
	var busy *protocol.Error
	// Nothing found is a new request, or the same export with other settings: both run.
	if existing == nil || existing.Retryable(fp) {
		// Retryable failures are replaced by the new attempt inside the same transaction.
		job, existing, busy = jobs.enqueueLocked(jobWork{placements: comparison}, info, nil, persistence{key: &key, fingerprint: fp, export: exportJSON})
	}
	jobs.mu.Unlock()
	if existing != nil {
		if existing.Fingerprint != fp {
			writeWorkerError(w, &protocol.Error{Code: "import_conflict", Message: "A different export was already imported with this session and request ID. " +
				"Click Sim again in WoW for a new request."})
			return
		}
		var snapshot ComparisonJob
		if json.Unmarshal(existing.Job.JSON, &snapshot) != nil {
			writeError(w, http.StatusInternalServerError, "store_error", "The stored job could not be read.")
			return
		}
		if !snapshot.terminal() {
			w.Header().Set("Location", "/api/v1/comparison-jobs/"+snapshot.ID+"/events")
		}
		writeJSON(w, http.StatusOK, ImportResponse{Job: snapshot, Duplicate: true})
		return
	}
	if busy != nil {
		writeWorkerError(w, busy)
		return
	}
	w.Header().Set("Location", "/api/v1/comparison-jobs/"+job.ID+"/events")
	writeJSON(w, http.StatusAccepted, ImportResponse{Job: job, Duplicate: false})
}
