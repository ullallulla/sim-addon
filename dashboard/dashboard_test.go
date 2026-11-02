package dashboard

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"needsim/protocol"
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

// The page must post to the import API with explicit settings, and offer only
// presets the adapter knows.
func TestImportSubmissionUsesTheImportAPIWithKnownPresets(t *testing.T) {
	script, html := read(t, "dashboard.js"), read(t, "index.html")
	if !regexp.MustCompile("/api/v1/imports\\?rotation=\\$\\{encodeURIComponent\\(rotation\\)\\}&preset=\\$\\{encodeURIComponent\\(").MatchString(script) {
		t.Fatal("dashboard.js must post to /api/v1/imports with explicit rotation and preset")
	}
	options := regexp.MustCompile(`<option value="([^"]+)"`).FindAllStringSubmatch(html, -1)
	known := map[string]bool{"fury": true, "arms": true, "assassination": true, "retribution": true, "holy_shock": true, "elemental": true, "enhancement": true, "shadow_testing": true, "smite_testing": true, "aff_wrack": true, "sm_ruin": true, "demo_fire_brand": true, "demo_shadow_brand": true, "destro": true, "protection": true, "protection_paladin": true, "feral_bear": true, "feral_cat": true, "balance": true, "arcaneFrostFill": true, "arcaneFireFill": true, "ffb": true, "deepFire": true, "frost": true, "default": true, "clean_weave": true, "melee": true, "turret": true, "turret_hawk": true, "combat": true, "subtlety": true, "unbuffed-v1": true, "fury-reference-v1": true}
	if len(options) != len(known) {
		t.Fatalf("expected %d rotation and preset options, found %d", len(known), len(options))
	}
	for _, option := range options {
		if !known[option[1]] {
			t.Errorf("unknown preset option %q", option[1])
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
