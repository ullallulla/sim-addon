package httpapi

import (
	"encoding/json"
	"mime"
	"net/http"
	"strconv"

	"needsim/protocol"
	"needsim/worker"
)

// BulkJobMeta records the character, settings and combination count behind a Gear
// Optimizer job so History and Reload work without re-parsing the full result.
type BulkJobMeta struct {
	CharacterID        string             `json:"character_id"`
	Class              string             `json:"class"`
	Rotation           string             `json:"rotation"`
	Preset             string             `json:"preset"`
	Options            *worker.RunOptions `json:"options,omitempty"`
	Combinations       int                `json:"combinations"`
	ItemCount          int                `json:"item_count"`
	RequireMeleeHitCap bool               `json:"require_melee_hit_cap,omitempty"`
	RequireSpellHitCap bool               `json:"require_spell_hit_cap,omitempty"`
	Example            bool               `json:"example,omitempty"`
}

func registerBulkCatalog(mux *http.ServeMux, options Options) {
	mux.HandleFunc("/api/v1/catalog/items", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET to search items.")
			return
		}
		if options.Worker == nil {
			unavailable(w, options.WorkerError)
			return
		}
		q := r.URL.Query()
		limit := 0
		if raw := q.Get("limit"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > 100 {
				writeError(w, http.StatusBadRequest, "invalid_query", "limit must be between 1 and 100.")
				return
			}
			limit = parsed
		}
		items, failure := options.Worker.SearchItems(worker.ItemSearchFilter{
			Class:    q.Get("class"),
			Rotation: q.Get("rotation"),
			Slot:     q.Get("slot"),
			Query:    q.Get("q"),
			Faction:  q.Get("faction"),
			Limit:    limit,
		})
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Items []worker.CatalogItemView `json:"items"`
		}{items})
	})

	mux.HandleFunc("/api/v1/catalog/enchants", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET to list enchants.")
			return
		}
		if options.Worker == nil {
			unavailable(w, options.WorkerError)
			return
		}
		q := r.URL.Query()
		itemID, err := strconv.Atoi(q.Get("item_id"))
		if err != nil || itemID <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_query", "Specify a positive item_id.")
			return
		}
		enchants, failure := options.Worker.ItemEnchants(q.Get("class"), itemID)
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Enchants []worker.CatalogEnchantView `json:"enchants"`
		}{enchants})
	})

	mux.HandleFunc("/api/v1/export/inspect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST with an addon export.")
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
		request, readError := protocol.ReadRequest(r.Body)
		if readError != nil {
			writeWorkerError(w, readError)
			return
		}
		inspection, failure := options.Worker.InspectExport(request)
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, inspection)
	})

	mux.HandleFunc("/api/v1/bulk/estimate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST with a bulk request.")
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
		req, readErr := worker.ReadBulkRequest(r.Body)
		if readErr != nil {
			writeWorkerError(w, readErr)
			return
		}
		est, failure := options.Worker.EstimateBulk(r.Context(), req)
		if failure != nil {
			writeWorkerError(w, failure)
			return
		}
		writeJSON(w, http.StatusOK, est)
	})
}

func (jobs *comparisonJobs) submitBulk(w http.ResponseWriter, r *http.Request) {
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
	defer r.Body.Close()
	req, readErr := worker.ReadBulkRequest(r.Body)
	if readErr != nil {
		writeWorkerError(w, readErr)
		return
	}
	est, valErr := jobs.options.Worker.ValidateBulk(r.Context(), req)
	if valErr != nil {
		writeWorkerError(w, valErr)
		return
	}
	if r.Context().Err() != nil || jobs.ctx.Err() != nil {
		writeError(w, http.StatusRequestTimeout, "simulation_canceled", "The request or service is shutting down.")
		return
	}
	exportJSON, _ := json.Marshal(req.Export)
	meta := &BulkJobMeta{
		CharacterID:        req.Export.Character.ID,
		Class:              req.Export.Character.Class,
		Rotation:           req.Settings.Rotation,
		Preset:             req.Settings.Preset,
		Options:            req.Settings.Options,
		Combinations:       est.Combinations,
		ItemCount:          len(req.Items),
		RequireMeleeHitCap: req.RequireMeleeHitCap,
		RequireSpellHitCap: req.RequireSpellHitCap,
		Example:            isExample(req.Export),
	}
	jobs.mu.Lock()
	job, _, busy := jobs.enqueueLocked(jobWork{bulk: req}, nil, meta, persistence{export: exportJSON})
	jobs.mu.Unlock()
	if busy != nil {
		writeWorkerError(w, busy)
		return
	}
	w.Header().Set("Location", "/api/v1/comparison-jobs/"+job.ID+"/events")
	writeJSON(w, http.StatusAccepted, job)
}
