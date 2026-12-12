package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"needsim/service/httpapi"
	"needsim/worker"
	"needsim/worker/engine"
)

func TestTalentsEndpointReturnsClassTreesAndPresets(t *testing.T) {
	handler := httpapi.NewHandler("dev", httpapi.Options{DisableRemoteItems: true})

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/talents/warrior", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", res.Code, res.Body.String())
	}
	var body worker.ClassTalents
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Class != "WARRIOR" || len(body.Trees) != 3 || body.Trees[0].Name != "Arms" || body.Trees[1].Name != "Fury" || body.Trees[2].Name != "Protection" {
		t.Fatalf("unexpected warrior trees: %+v", body)
	}
	if len(body.Presets) < 2 {
		t.Fatalf("expected reference presets for warrior, got %+v", body.Presets)
	}

	// Unknown class returns 422
	bad := httptest.NewRecorder()
	handler.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/talents/deathknight", nil))
	if bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for unknown class, got %d", bad.Code)
	}

	// Non-GET returns 405
	method := httptest.NewRecorder()
	handler.ServeHTTP(method, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7331/api/v1/talents/warrior", nil))
	if method.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST, got %d", method.Code)
	}
}

func TestSpellIconAndTooltipEndpoints(t *testing.T) {
	// Test offline fallback first
	offline := httpapi.NewHandler("dev", httpapi.Options{DisableRemoteItems: true})
	iconRes := httptest.NewRecorder()
	offline.ServeHTTP(iconRes, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/spells/23881/icon", nil))
	if iconRes.Code != http.StatusOK || !strings.Contains(iconRes.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("expected fallback SVG for offline spell icon, got %d %q", iconRes.Code, iconRes.Header().Get("Content-Type"))
	}

	tipRes := httptest.NewRecorder()
	offline.ServeHTTP(tipRes, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/spells/23881/tooltip?rank=1", nil))
	if tipRes.Code != http.StatusOK {
		t.Fatalf("expected 200 for offline spell tooltip, got %d: %s", tipRes.Code, tipRes.Body.String())
	}
	var tip httpapi.SpellTooltip
	if err := json.Unmarshal(tipRes.Body.Bytes(), &tip); err != nil {
		t.Fatal(err)
	}
	if tip.Name != "Bloodthirst" || tip.Source != "fallback" || len(tip.Rows) < 2 {
		t.Fatalf("unexpected fallback spell tooltip: %+v", tip)
	}
	for _, id := range []string{"25890", "25895"} {
		response := httptest.NewRecorder()
		offline.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/spells/"+id+"/tooltip", nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "no effect in Forever") {
			t.Errorf("missing legacy blessing notice for %s: %s", id, response.Body)
		}
	}

	// Test remote Wowhead spell tooltip & icon fetch + caching
	var gotQuery url.Values
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/forever/tooltip/spell/23881"):
			gotQuery = r.URL.Query()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"Bloodthirst","icon":"spell_nature_bloodlust","tooltip":"<table><tr><td><b>Bloodthirst</b><br /><span>Rank 1</span><br /><span class=\"q\">Instantly attack the target.</span></td></tr></table>"}`))
		case strings.HasPrefix(r.URL.Path, "/medium/spell_nature_bloodlust.jpg"):
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	online := httpapi.NewHandler("dev", httpapi.Options{
		CacheDir:              t.TempDir(),
		ItemAssetClient:       upstream.Client(),
		WowheadTooltipBaseURL: upstream.URL,
		WowheadIconBaseURL:    upstream.URL,
	})

	remTip := httptest.NewRecorder()
	online.ServeHTTP(remTip, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/spells/23881/tooltip?rank=1&def=135461", nil))
	if remTip.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", remTip.Code)
	}
	var parsed httpapi.SpellTooltip
	if err := json.Unmarshal(remTip.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Source != "wowhead" || parsed.Name != "Bloodthirst" || gotQuery.Get("def") != "135461" || gotQuery.Get("rank") != "1" || gotQuery.Get("dataEnv") != "16" {
		t.Fatalf("unexpected wowhead spell tooltip: %+v query=%v", parsed, gotQuery)
	}

	remIcon := httptest.NewRecorder()
	online.ServeHTTP(remIcon, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/spells/23881/icon", nil))
	if remIcon.Code != http.StatusOK || remIcon.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected fetched png spell icon, got %d %q", remIcon.Code, remIcon.Header().Get("Content-Type"))
	}
}

func TestImportWithCustomTalentsHasDistinctFingerprintAndPreservesOptions(t *testing.T) {
	lock, err := engine.Pinned()
	if err != nil {
		t.Fatal(err)
	}
	sim := &simulatorStub{info: worker.Info{EngineRevision: lock.Revision, EngineSHA256: "test"}}
	handler := httpapi.NewHandler("dev", httpapi.Options{Worker: sim, DisableRemoteItems: true})
	body := exportBody(t, nil)

	submit := func(optionsJSON string) httpapi.ImportResponse {
		t.Helper()
		u := "http://127.0.0.1:7331/api/v1/imports?rotation=fury&preset=unbuffed-v1"
		if optionsJSON != "" {
			u += "&options=" + url.QueryEscape(optionsJSON)
		}
		req := httptest.NewRequest(http.MethodPost, u, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusAccepted && res.Code != http.StatusOK {
			t.Fatalf("import failed (%d): %s", res.Code, res.Body.String())
		}
		var out httpapi.ImportResponse
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	first := submit("")
	second := submit(`{"talents":"30303213132215201-55050000002-2"}`)
	if first.Job.Import.Fingerprint == second.Job.Import.Fingerprint {
		t.Fatal("custom talents override must produce a distinct import fingerprint")
	}
	if second.Duplicate {
		t.Fatal("same export with different talents must not be treated as a duplicate")
	}
	if second.Job.Import.Options == nil || second.Job.Import.Options.Talents != "30303213132215201-55050000002-2" {
		t.Fatalf("import did not retain custom talents option: %+v", second.Job.Import.Options)
	}

	// Trailing zeros normalize to the same fingerprint (duplicate = true)
	third := submit(`{"talents":"30303213132215201-5505000000200-200"}`)
	if !third.Duplicate || third.Job.ID != second.Job.ID {
		t.Fatalf("equivalent talent string with trailing zeros should deduplicate: third=%+v second=%+v", third, second)
	}
}
