package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"needsim/service/httpapi"
	"needsim/worker"
)

// Minimal valid 1x1 JPEG bytes for testing image proxying and content-type validation.
var sampleJPEG = []byte{
	0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46, 0x49, 0x46, 0x00, 0x01, 0x01, 0x01, 0x00, 0x48,
	0x00, 0x48, 0x00, 0x00, 0xff, 0xdb, 0x00, 0x43, 0x00, 0x03, 0x02, 0x02, 0x03, 0x02, 0x02, 0x03,
	0x03, 0x03, 0x03, 0x04, 0x03, 0x03, 0x04, 0x05, 0x08, 0x05, 0x05, 0x04, 0x04, 0x05, 0x0a, 0x07,
	0x07, 0x06, 0x08, 0x0c, 0x0a, 0x0c, 0x0c, 0x0b, 0x0a, 0x0b, 0x0b, 0x0d, 0x0e, 0x12, 0x10, 0x0d,
	0x0e, 0x11, 0x0e, 0x0b, 0x0b, 0x10, 0x16, 0x10, 0x11, 0x13, 0x14, 0x15, 0x15, 0x15, 0x0c, 0x0f,
	0x17, 0x18, 0x16, 0x14, 0x18, 0x12, 0x14, 0x15, 0x14, 0xff, 0xc0, 0x00, 0x0b, 0x08, 0x00, 0x01,
	0x00, 0x01, 0x01, 0x01, 0x11, 0x00, 0xff, 0xc4, 0x00, 0x14, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x09, 0xff, 0xc4, 0x00, 0x14,
	0x10, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0xff, 0xda, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3f, 0x00, 0x7f, 0x00, 0xff, 0xd9,
}

func TestItemTooltipAndIconProxyWithDiskCache(t *testing.T) {
	var tooltipHits, iconHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/forever/tooltip/item/13965":
			tooltipHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":    "Blackhand's Breadth",
				"quality": 3,
				"icon":    "inv_misc_armorkit_09",
				"tooltip": `<table><tr><td><!--nstart--><b class="q3">Blackhand&#39;s Breadth</b><!--nend--><span class="q"><br>Item Level <!--ilvl-->63</span><br />Binds when picked up<br />Unique-Equipped<table width="100%"><tr><td>Trinket</td><th><span class="q1"></span></th></tr></table></td></tr></table><table><tr><td><span class="q2">Equip: <a href="/spell=1" class="q2">Improves your chance to get a Critical Strike with Melee and Ranged attacks by 1.0%.</a></span><br /><span class="q2">Use: Marks your target, increasing your Critical Strike chance against them by 5% for 20 sec. (5 Min Cooldown)</span><div class="whtt-sellprice">Sell Price: <span class="moneygold">2</span> <span class="moneysilver">30</span> <span class="moneycopper">33</span></div></td></tr></table>`,
			})
		case r.URL.Path == "/medium/inv_misc_armorkit_09.jpg":
			iconHits.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(sampleJPEG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	cacheDir := t.TempDir()
	handler := httpapi.NewHandler("test", httpapi.Options{
		Worker:                newDashboardSimulator(),
		CacheDir:              cacheDir,
		ItemAssetClient:       upstream.Client(),
		WowheadTooltipBaseURL: upstream.URL,
		WowheadIconBaseURL:    upstream.URL,
	})

	// 1. Tooltip fetches Wowhead HTML, parses structured rows + money spans, and caches it.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/items/13965/tooltip", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("tooltip status %d: %s", rec.Code, rec.Body.String())
	}
	var tip worker.ItemTooltip
	if err := json.Unmarshal(rec.Body.Bytes(), &tip); err != nil {
		t.Fatal(err)
	}
	if tip.Source != "wowhead" || tip.Name != "Blackhand's Breadth" || tip.Quality != "rare" || tip.IconURL != "/api/v1/items/13965/icon" {
		t.Fatalf("unexpected tooltip metadata: %+v", tip)
	}
	if len(tip.Rows) < 7 {
		t.Fatalf("expected structured rows, got %+v", tip.Rows)
	}
	// Verify apostrophe decoding, equip/use lines, and money spans.
	var sawTitle, sawEquip, sawGold, sawSilver, sawCopper bool
	for _, row := range tip.Rows {
		for _, span := range row.Left {
			if span.Text == "Blackhand's Breadth" && strings.Contains(span.Class, "q3") {
				sawTitle = true
			}
			if strings.Contains(span.Text, "Improves your chance to get a Critical Strike") && strings.Contains(span.Class, "q2") {
				sawEquip = true
			}
			if span.Class == "moneygold" && span.Text == "2" {
				sawGold = true
			}
			if span.Class == "moneysilver" && span.Text == "30" {
				sawSilver = true
			}
			if span.Class == "moneycopper" && span.Text == "33" {
				sawCopper = true
			}
		}
	}
	if !sawTitle || !sawEquip || !sawGold || !sawSilver || !sawCopper {
		t.Fatalf("missing parsed tooltip parts (title=%v equip=%v g=%v s=%v c=%v): %+v", sawTitle, sawEquip, sawGold, sawSilver, sawCopper, tip.Rows)
	}

	// Second call hits memory cache without another upstream request.
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/items/13965/tooltip", nil))
	if rec2.Code != http.StatusOK || tooltipHits.Load() != 1 {
		t.Fatalf("expected cached tooltip (hits=%d)", tooltipHits.Load())
	}

	// 2. Icon fetches JPEG, caches it on disk and in memory.
	iconRec := httptest.NewRecorder()
	handler.ServeHTTP(iconRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/items/13965/icon", nil))
	if iconRec.Code != http.StatusOK || iconRec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("unexpected icon response: %d %q", iconRec.Code, iconRec.Header().Get("Content-Type"))
	}
	if !strings.Contains(iconRec.Header().Get("Cache-Control"), "max-age=86400") {
		t.Fatalf("expected cacheable icon header, got %q", iconRec.Header().Get("Cache-Control"))
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "item-cache", "icons", "inv_misc_armorkit_09.jpg")); err != nil {
		t.Fatalf("expected icon disk cache file: %v", err)
	}
	if iconHits.Load() != 1 {
		t.Fatalf("expected 1 icon upstream hit, got %d", iconHits.Load())
	}
}

func TestItemTooltipAndIconOfflineFallback(t *testing.T) {
	handler := httpapi.NewHandler("test", httpapi.Options{
		Worker:             newDashboardSimulator(),
		DisableRemoteItems: true,
	})

	// Tooltip falls back to worker catalog when remote is disabled/unavailable.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/items/13965/tooltip", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("fallback tooltip status %d: %s", rec.Code, rec.Body.String())
	}
	var tip worker.ItemTooltip
	if err := json.Unmarshal(rec.Body.Bytes(), &tip); err != nil {
		t.Fatal(err)
	}
	if tip.Source != "catalog" || tip.Name != "Stub Item" {
		t.Fatalf("expected catalog fallback, got %+v", tip)
	}

	// Icon falls back to crisp SVG placeholder when remote is disabled/unavailable.
	iconRec := httptest.NewRecorder()
	handler.ServeHTTP(iconRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/items/13965/icon", nil))
	if iconRec.Code != http.StatusOK || !strings.HasPrefix(iconRec.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("expected SVG fallback icon, got %d %q", iconRec.Code, iconRec.Header().Get("Content-Type"))
	}

	// Invalid IDs return 400.
	bad := httptest.NewRecorder()
	handler.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/items/0/tooltip", nil))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for item 0, got %d", bad.Code)
	}
}
