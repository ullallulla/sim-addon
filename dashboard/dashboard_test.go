package dashboard

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"needsim/protocol"
	"needsim/worker"
)

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := fs.ReadFile(Files, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A byId("…") naming an id that is missing from the page throws in the browser
// and no Go test would notice; check them mechanically.
func TestEveryScriptElementIDExistsInThePage(t *testing.T) {
	html, script := read(t, "index.html"), read(t, "dashboard.js")
	ids := map[string]bool{}
	for _, match := range regexp.MustCompile(`id="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		if ids[match[1]] {
			t.Errorf("duplicate id %q in index.html", match[1])
		}
		ids[match[1]] = true
	}
	for _, match := range regexp.MustCompile("byId\\([\"']([^\"'$`]+)[\"']\\)").FindAllStringSubmatch(script, -1) {
		if !ids[match[1]] {
			t.Errorf("dashboard.js uses id %q that index.html does not define", match[1])
		}
	}
	// Ids built from a variant name: baseline/candidate.
	for _, variant := range []string{"baseline", "candidate"} {
		for _, suffix := range []string{"-bar", "-chart-value"} {
			if !ids[variant+suffix] {
				t.Errorf("missing %s", variant+suffix)
			}
		}
	}
}

// The content security policy blocks inline styles and handlers, and the smoke
// scripts fail on CSP console errors.
func TestPageHasNoInlineStylesOrHandlers(t *testing.T) {
	html := read(t, "index.html")
	if regexp.MustCompile(`\sstyle=`).MatchString(html) || regexp.MustCompile(`\son[a-z]+=`).MatchString(html) {
		t.Fatal("index.html contains an inline style or event-handler attribute")
	}
}

func TestIterationPresetMatchesDefault(t *testing.T) {
	html := read(t, "index.html")
	want := `data-iterations="` + strconv.Itoa(worker.DefaultComparisonIterations) + `">5,000 · Default`
	if worker.DefaultComparisonIterations != 5000 || !strings.Contains(html, want) {
		t.Fatal("the default iterations button and simulator must agree on 5,000")
	}
}

func TestPasteLimitMatchesTheExportContract(t *testing.T) {
	match := regexp.MustCompile(`MAX_EXPORT_BYTES = (\d+) \* (\d+);`).FindStringSubmatch(read(t, "dashboard.js"))
	if match == nil {
		t.Fatal("MAX_EXPORT_BYTES not found in dashboard.js")
	}
	a, _ := strconv.Atoi(match[1])
	b, _ := strconv.Atoi(match[2])
	if a*b != protocol.MaxRequestBytes {
		t.Fatalf("dashboard limit %d != protocol.MaxRequestBytes %d", a*b, protocol.MaxRequestBytes)
	}
}

// The page checks the options' size before sending them, against the limit the service enforces, and explains a
// refusal of them rather than calling the request malformed.
func TestOptionsLimitMatchesTheService(t *testing.T) {
	script := read(t, "dashboard.js")
	match := regexp.MustCompile(`MAX_OPTIONS_BYTES = (\d+) \* (\d+);`).FindStringSubmatch(script)
	if match == nil {
		t.Fatal("MAX_OPTIONS_BYTES not found in dashboard.js")
	}
	a, _ := strconv.Atoi(match[1])
	b, _ := strconv.Atoi(match[2])
	if a*b != worker.MaxOptionsBytes {
		t.Fatalf("dashboard options limit %d != worker.MaxOptionsBytes %d", a*b, worker.MaxOptionsBytes)
	}
	for _, want := range []string{"optionChoices?.max_options_bytes", `case "options_too_large":`} {
		if !strings.Contains(script, want) {
			t.Errorf("dashboard.js must use %s", want)
		}
	}
}

// When the progress stream drops, the page asks about the comparison it follows, so one opened from the History is
// not replaced by a newer one.
func TestStreamRecoveryAsksAboutTheFollowedJob(t *testing.T) {
	handler := regexp.MustCompile(`(?s)connection\.onerror = async \(\) => \{(.*?)\n  \};`).FindStringSubmatch(read(t, "dashboard.js"))
	if handler == nil {
		t.Fatal("the progress stream's error handler was not found")
	}
	if strings.Contains(handler[1], "/latest") || !strings.Contains(handler[1], "comparison-jobs/${encodeURIComponent(job.id)}") {
		t.Fatal("the stream's error handler must look up the followed job by its ID, not the latest job")
	}
}

// Browsers silently truncate pasted text to maxlength.
func TestPasteFieldHasNoLengthLimit(t *testing.T) {
	if regexp.MustCompile(`(?i)maxlength`).MatchString(read(t, "index.html")) {
		t.Fatal("the export field must not set maxlength")
	}
}

func TestStatusPanelUsesTheStatusAPI(t *testing.T) {
	script, html := read(t, "dashboard.js"), read(t, "index.html")
	for _, want := range []string{"/api/v1/status", "/api/v1/update/check"} {
		if !strings.Contains(script, want) {
			t.Errorf("dashboard.js must use %s", want)
		}
	}
	for _, id := range []string{`id="update-status"`, `id="update-check"`} {
		if !strings.Contains(html, id) {
			t.Errorf("index.html lacks %s", id)
		}
	}
}

// The page must post to the import API with explicit settings. Its rotation and preset
// menus come from the service's registry (GET /api/v1/rotations), so the page holds
// no list of rotations, tanks or Engineering references to fall out of date.
func TestImportSubmissionUsesTheImportAPIWithTheServedMenu(t *testing.T) {
	script, html := read(t, "dashboard.js"), read(t, "index.html")
	if !regexp.MustCompile("/api/v1/imports\\?rotation=\\$\\{encodeURIComponent\\(rotation\\)\\}&preset=\\$\\{encodeURIComponent\\(").MatchString(script) {
		t.Fatal("dashboard.js must post to /api/v1/imports with explicit rotation and preset")
	}
	if !strings.Contains(script, `jsonRequest("/api/v1/rotations")`) {
		t.Fatal("dashboard.js must load its rotation menu from /api/v1/rotations")
	}
	for _, id := range []string{"rotation", "preset"} {
		menu := regexp.MustCompile(`<select id="` + id + `"[^>]*>([\s\S]*?)</select>`).FindStringSubmatch(html)
		if menu == nil {
			t.Fatalf("the page needs its #%s menu", id)
		}
		if options := regexp.MustCompile(`<option value="([^"]+)"`).FindAllStringSubmatch(menu[1], -1); len(options) != 0 {
			t.Fatalf("#%s must be filled from the service, but the page lists %v", id, options)
		}
	}
	for _, copied := range []string{"fury-reference-v1", "TANK_ROTATIONS", "ROTATIONS_NEEDING_ENGINEERING", "ROTATIONS_WITHOUT_UNBUFFED", `"protection_paladin"`} {
		if strings.Contains(script, copied) {
			t.Fatalf("dashboard.js still holds a copy of the registry: %s", copied)
		}
	}
}

// The ability breakdown needs its table and selector, and must stay hidden for results
// saved before the engine's per-ability data was kept.
func TestAbilityBreakdownHasItsMarkupAndHidesWithoutData(t *testing.T) {
	html, script := read(t, "index.html"), read(t, "dashboard.js")
	for _, id := range []string{"ability-breakdown", "breakdown-variant", "breakdown-rows"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("index.html lacks #%s", id)
		}
	}
	if !strings.Contains(script, "renderBreakdown(result)") || !strings.Contains(script, "section.hidden = !(result.baseline.abilities?.length") {
		t.Fatal("the breakdown must be drawn from the result and hidden when it has no abilities")
	}
}

func TestGearOptimizerUsesBulkAndCatalogAPIs(t *testing.T) {
	html, script, css := read(t, "index.html"), read(t, "dashboard.js"), read(t, "dashboard.css")
	for _, id := range []string{"mode-compare", "mode-bulk", "bulk-builder", "bulk-slots", "bulk-picker", "bulk-submit", "bulk-estimate-plan", "bulk-progress-box", "bulk-stage-steps", "bulk-result", "bulk-stage-summary", "bulk-table", "bulk-require-melee-hit-cap", "bulk-require-spell-hit-cap"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("index.html lacks #%s", id)
		}
	}
	for _, endpoint := range []string{"/api/v1/catalog/items", "/api/v1/catalog/enchants", "/api/v1/export/inspect", "/api/v1/bulk/estimate", "/api/v1/bulk-jobs", "require_melee_hit_cap", "require_spell_hit_cap", "equipped_enchant_overrides", "equippedEnchantSlot", "bulk-equipped-controls"} {
		if !strings.Contains(script, endpoint) {
			t.Errorf("dashboard.js must call %s", endpoint)
		}
	}
	for _, cls := range []string{".bulk-equipped-controls", ".bulk-enchant-changed-tag", ".bulk-reset-enchant-btn"} {
		if !strings.Contains(css, cls) {
			t.Errorf("dashboard.css missing %q", cls)
		}
	}
}

func TestItemIconsAndHoverTooltipsAreWired(t *testing.T) {
	html, script, css := read(t, "index.html"), read(t, "dashboard.js"), read(t, "dashboard.css")
	for _, want := range []string{"/api/v1/items/", "/icon", "/tooltip", "item-icon-frame", "item-tooltip-portal", "initializeItemTooltips()"} {
		if !strings.Contains(script, want) {
			t.Errorf("dashboard.js missing %q", want)
		}
	}
	for _, want := range []string{".item-display", ".item-icon-frame", ".item-tooltip-portal", ".tt-moneygold"} {
		if !strings.Contains(css, want) {
			t.Errorf("dashboard.css missing %q", want)
		}
	}
	if !strings.Contains(html, `data-item-id="11604"`) || !strings.Contains(html, `data-item-id="12618"`) {
		t.Error("index.html fixture panel must attach item icon frames with data-item-id")
	}
}

func TestTalentSelectorIsWired(t *testing.T) {
	html, script, css := read(t, "index.html"), read(t, "dashboard.js"), read(t, "dashboard.css")
	for _, id := range []string{
		"talents-summary", "talents-edit", "talents-reset", "talents-error",
		"talent-modal", "talent-trees", "talent-preset-select",
		"talent-string-input", "talent-string-apply", "talent-string-copy",
		"talent-modal-reset", "talent-modal-clear", "talent-modal-done",
	} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("index.html lacks #%s", id)
		}
	}
	for _, want := range []string{"/api/v1/talents/", "/api/v1/spells/", "initializeTalentSelector()", "activeCustomTalents()", "findBrokenTalents"} {
		if !strings.Contains(script, want) {
			t.Errorf("dashboard.js missing %q", want)
		}
	}
	for _, want := range []string{".talent-modal", ".talent-trees", ".talent-grid", ".talent-node", ".talent-arrow"} {
		if !strings.Contains(css, want) {
			t.Errorf("dashboard.css missing %q", want)
		}
	}
}

func TestHistoryLoadAwaitsOptionsInspectionAndPreservesRotation(t *testing.T) {
	script := read(t, "dashboard.js")
	fn := regexp.MustCompile(`(?s)async function applyHistoryLoad\(id\) \{(.*?)\n\}`).FindStringSubmatch(script)
	if fn == nil {
		t.Fatal("applyHistoryLoad not found in dashboard.js")
	}
	body := fn[1]
	for _, want := range []string{
		"Promise.all([menuLoaded, optionsLoaded])",
		"preserveRotation: kept",
		"skipBulkInspect: isBulkHistory",
		"await inspectExportForBulk(text, seq, { skipAutoPoolSync: true, force: true })",
		"await restoreBulkRequest(data.bulk_request)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("applyHistoryLoad must contain %q so history loads in a new tab restore buffs, rotation, and gear reliably", want)
		}
	}
}

func TestDashboardV2LayoutAndInteractiveFeaturesAreWired(t *testing.T) {
	html, script, css := read(t, "index.html"), read(t, "dashboard.js"), read(t, "dashboard.css")
	for _, id := range []string{
		"mode-history", "history-count", "active-queue", "active-queue-cards",
		"settings-drawer", "open-settings-drawer", "quick-raid", "quick-unbuffed",
		"consumables-drawer", "open-consumables-drawer", "consumables-drawer-rerun", "cons-search",
		"duration-chips", "iterations-chips", "setup-fight-summary",
		"history-search", "history-filters", "history-preview",
		"bulk-slot-toolbar", "bulk-filter-choices", "bulk-filter-all", "bulk-collapse-toggle",
		"bulk-ranked-section", "bulk-ranked-cards", "bulk-ranked-axis", "bulk-swaps-table",
		"placement-hero", "single-interval-track",
	} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("index.html lacks v2 element #%s", id)
		}
	}
	for _, fn := range []string{
		"createIntervalTrack(", "verdictPill(", "renderActiveQueue()", "renderHistoryList()",
		"selectHistoryPreview(", "initializeSettingsDrawer()", "renderBulkRankedCards(",
		"renderLoadoutIcons(loadout.changes)", "renderBulkSwapsSection(",
		"actionChoice(", "actionIcon(", "filterConsumables(", `initializeDrawer("consumables-drawer")`,
	} {
		if !strings.Contains(script, fn) {
			t.Errorf("dashboard.js missing v2 function %s", fn)
		}
	}
	for _, cls := range []string{
		".topbar", ".active-queue", ".interval-track", ".verdict-pill",
		".drawer-panel", ".history-split", ".bulk-loadout-card", ".bulk-swap-icons", ".bulk-whisker-track",
	} {
		if !strings.Contains(css, cls) {
			t.Errorf("dashboard.css missing v2 style %q", cls)
		}
	}
}
