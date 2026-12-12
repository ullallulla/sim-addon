package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"needsim/worker"
	itemdata "needsim/worker/items"
)

const (
	defaultWowheadTooltipBase = "https://nether.wowhead.com"
	defaultWowheadIconBase    = "https://wow.zamimg.com/images/wow/icons"
	maxIconBytes              = 256 * 1024
	maxTooltipBytes           = 512 * 1024
	remoteFetchTimeout        = 4 * time.Second
)

var validIconName = regexp.MustCompile(`^[a-z0-9_-]{1,128}$`)

// fallbackIconSVG is a crisp WoW-style framed placeholder shown when an item's icon
// cannot be fetched (for example, while offline or for an unknown item).
const fallbackIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 36 36" width="36" height="36">` +
	`<rect x="1" y="1" width="34" height="34" rx="4" fill="#182032" stroke="#4f5f7a" stroke-width="2"/>` +
	`<text x="18" y="24" text-anchor="middle" font-family="system-ui,sans-serif" font-size="18" font-weight="700" fill="#d4b879">?</text>` +
	`</svg>`

var wowheadQualityNames = map[int]string{
	0: "poor",
	1: "common",
	2: "uncommon",
	3: "rare",
	4: "epic",
	5: "legendary",
	6: "artifact",
	7: "heirloom",
}

type cachedIcon struct {
	data        []byte
	contentType string
}

type SpellTooltip struct {
	SpellID int                 `json:"spell_id"`
	Name    string              `json:"name"`
	Icon    string              `json:"icon,omitempty"`
	IconURL string              `json:"icon_url"`
	Source  string              `json:"source"`
	Rows    []worker.TooltipRow `json:"rows"`
}

type itemAssets struct {
	worker         Simulator
	cacheDir       string
	disableRemote  bool
	tooltipBaseURL string
	iconBaseURL    string
	client         *http.Client

	mu                   sync.Mutex
	iconBytes            map[string]cachedIcon
	discoveredIcons      map[int]string
	discoveredSpellIcons map[int]string
	tooltips             map[string]*worker.ItemTooltip
	spellTooltips        map[string]*SpellTooltip
	inFlightIcons        map[string]chan struct{}
	inFlightTips         map[string]chan struct{}
	inFlightSpellTips    map[string]chan struct{}
}

func newItemAssets(options Options) *itemAssets {
	client := options.ItemAssetClient
	if client == nil {
		client = &http.Client{Timeout: remoteFetchTimeout}
	}
	tooltipBase := strings.TrimRight(options.WowheadTooltipBaseURL, "/")
	if tooltipBase == "" {
		tooltipBase = defaultWowheadTooltipBase
	}
	iconBase := strings.TrimRight(options.WowheadIconBaseURL, "/")
	if iconBase == "" {
		iconBase = defaultWowheadIconBase
	}
	return &itemAssets{
		worker:               options.Worker,
		cacheDir:             options.CacheDir,
		disableRemote:        options.DisableRemoteItems,
		tooltipBaseURL:       tooltipBase,
		iconBaseURL:          iconBase,
		client:               client,
		iconBytes:            map[string]cachedIcon{},
		discoveredIcons:      map[int]string{},
		discoveredSpellIcons: map[int]string{},
		tooltips:             map[string]*worker.ItemTooltip{},
		spellTooltips:        map[string]*SpellTooltip{},
		inFlightIcons:        map[string]chan struct{}{},
		inFlightTips:         map[string]chan struct{}{},
		inFlightSpellTips:    map[string]chan struct{}{},
	}
}

func registerItemAssets(mux *http.ServeMux, options Options) {
	assets := newItemAssets(options)
	mux.HandleFunc("/api/v1/items/{id}/icon", assets.handleIcon)
	mux.HandleFunc("/api/v1/items/{id}/tooltip", assets.handleTooltip)
	mux.HandleFunc("/api/v1/spells/{id}/icon", assets.handleSpellIcon)
	mux.HandleFunc("/api/v1/spells/{id}/tooltip", assets.handleSpellTooltip)
}

func (a *itemAssets) handleIcon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for item icons.")
		return
	}
	itemID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || itemID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_query", "Specify a positive item ID.")
		return
	}
	iconName := a.resolveIconName(r.Context(), itemID)
	if iconName != "" {
		if img, ok := a.loadIconBytes(r.Context(), iconName); ok {
			w.Header().Set("Content-Type", img.contentType)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(img.data)
			}
			return
		}
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(fallbackIconSVG))
	}
}

func (a *itemAssets) handleTooltip(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for item tooltips.")
		return
	}
	itemID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || itemID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_query", "Specify a positive item ID.")
		return
	}
	q := r.URL.Query()
	enchantID := 0
	if raw := q.Get("enchant"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "invalid_query", "enchant must be a non-negative integer.")
			return
		}
		enchantID = parsed
	}
	suffixID := 0
	if raw := q.Get("suffix"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_query", "suffix must be an integer.")
			return
		}
		suffixID = parsed
	}

	tip := a.loadTooltip(r.Context(), itemID, enchantID, suffixID)
	if tip.Source == "wowhead" {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	writeJSON(w, http.StatusOK, tip)
}

func (a *itemAssets) handleSpellIcon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for spell icons.")
		return
	}
	spellID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || spellID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_query", "Specify a positive spell ID.")
		return
	}
	iconName := a.resolveSpellIconName(r.Context(), spellID)
	if iconName != "" {
		if img, ok := a.loadIconBytes(r.Context(), iconName); ok {
			w.Header().Set("Content-Type", img.contentType)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(img.data)
			}
			return
		}
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(fallbackIconSVG))
	}
}

func (a *itemAssets) handleSpellTooltip(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET for spell tooltips.")
		return
	}
	spellID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || spellID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_query", "Specify a positive spell ID.")
		return
	}
	q := r.URL.Query()
	rank := 1
	if raw := q.Get("rank"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > 10 {
			writeError(w, http.StatusBadRequest, "invalid_query", "rank must be an integer between 0 and 10.")
			return
		}
		rank = parsed
	}
	defID := 0
	if raw := q.Get("def"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "invalid_query", "def must be a non-negative integer.")
			return
		}
		defID = parsed
	}
	if defID == 0 {
		if meta, ok := worker.TalentSpellInfo(spellID); ok {
			defID = meta.DefinitionID
		}
	}
	tip := a.loadSpellTooltip(r.Context(), spellID, rank, defID)
	if tip.Source == "wowhead" {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	writeJSON(w, http.StatusOK, tip)
}

// Forever keeps these switches for old saved setups but no longer has spell
// records for them. Do not present an older game's effects as simulated.
var retiredBlessings = map[int]struct{ name, icon string }{
	25890: {"Greater Blessing of Light", "spell_holy_greaterblessingoflight"},
	25895: {"Greater Blessing of Salvation", "spell_holy_greaterblessingofsalvation"},
}

func (a *itemAssets) resolveSpellIconName(ctx context.Context, spellID int) string {
	if old, ok := retiredBlessings[spellID]; ok {
		return old.icon
	}
	if meta, ok := worker.TalentSpellInfo(spellID); ok && validIconName.MatchString(meta.Icon) {
		return meta.Icon
	}
	a.mu.Lock()
	icon := a.discoveredSpellIcons[spellID]
	a.mu.Unlock()
	if validIconName.MatchString(icon) {
		return icon
	}
	if a.disableRemote {
		return ""
	}
	defID := 0
	if meta, ok := worker.TalentSpellInfo(spellID); ok {
		defID = meta.DefinitionID
	}
	if tip := a.fetchOrLoadWowheadSpellTooltip(ctx, spellID, 1, defID); tip != nil && validIconName.MatchString(tip.Icon) {
		return tip.Icon
	}
	return ""
}

func (a *itemAssets) loadSpellTooltip(ctx context.Context, spellID, rank, defID int) *SpellTooltip {
	if old, ok := retiredBlessings[spellID]; ok {
		return &SpellTooltip{
			SpellID: spellID, Name: old.name, Icon: old.icon, Source: "legacy",
			IconURL: fmt.Sprintf("/api/v1/spells/%d/icon", spellID),
			Rows: []worker.TooltipRow{
				{Left: []worker.TooltipSpan{{Text: old.name, Class: "q1 bold"}}},
				{Left: []worker.TooltipSpan{{Text: "This blessing has no effect in Forever. It is kept for compatibility with saved settings.", Class: "q"}}},
			},
		}
	}
	if !a.disableRemote {
		if tip := a.fetchOrLoadWowheadSpellTooltip(ctx, spellID, rank, defID); tip != nil {
			return tip
		}
	}
	meta, known := worker.TalentSpellInfo(spellID)
	name := fmt.Sprintf("Spell #%d", spellID)
	icon := ""
	rows := []worker.TooltipRow{}
	if known && meta.Name != "" {
		name = meta.Name
		icon = meta.Icon
	}
	rows = append(rows, worker.TooltipRow{Left: []worker.TooltipSpan{{Text: name, Class: "q1 bold"}}})
	if known && meta.MaxRank > 0 {
		shownRank := rank
		if shownRank < 1 {
			shownRank = 1
		}
		rows = append(rows, worker.TooltipRow{Left: []worker.TooltipSpan{{Text: fmt.Sprintf("Rank %d/%d", shownRank, meta.MaxRank), Class: "q"}}})
	} else if rank > 0 {
		rows = append(rows, worker.TooltipRow{Left: []worker.TooltipSpan{{Text: fmt.Sprintf("Rank %d", rank), Class: "q"}}})
	}
	rows = append(rows, worker.TooltipRow{Space: true, Left: []worker.TooltipSpan{{Text: fmt.Sprintf("Spell ID %d", spellID), Class: "q0"}}})
	return &SpellTooltip{
		SpellID: spellID,
		Name:    name,
		Icon:    icon,
		IconURL: fmt.Sprintf("/api/v1/spells/%d/icon", spellID),
		Source:  "fallback",
		Rows:    rows,
	}
}

func (a *itemAssets) fetchOrLoadWowheadSpellTooltip(ctx context.Context, spellID, rank, defID int) *SpellTooltip {
	key := fmt.Sprintf("%d_%d_%d", spellID, rank, defID)
	for {
		a.mu.Lock()
		if cached, ok := a.spellTooltips[key]; ok {
			a.mu.Unlock()
			return cached
		}
		if wait, busy := a.inFlightSpellTips[key]; busy {
			a.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil
			}
		}
		done := make(chan struct{})
		a.inFlightSpellTips[key] = done
		a.mu.Unlock()

		var loaded *SpellTooltip
		if data, err := a.readDiskCache("spell-tooltips", key+".json"); err == nil && len(data) > 0 {
			var parsed SpellTooltip
			if json.Unmarshal(data, &parsed) == nil && len(parsed.Rows) > 0 {
				loaded = &parsed
			}
		}
		if loaded == nil {
			if tip, err := a.fetchWowheadSpellTooltip(ctx, spellID, rank, defID); err == nil && tip != nil {
				loaded = tip
				if encoded, err := json.Marshal(tip); err == nil {
					a.writeDiskCache("spell-tooltips", key+".json", encoded)
				}
			}
		}

		a.mu.Lock()
		if loaded != nil {
			a.spellTooltips[key] = loaded
			if validIconName.MatchString(loaded.Icon) {
				a.discoveredSpellIcons[spellID] = loaded.Icon
			}
		}
		delete(a.inFlightSpellTips, key)
		close(done)
		a.mu.Unlock()
		return loaded
	}
}

func (a *itemAssets) fetchWowheadSpellTooltip(ctx context.Context, spellID, rank, defID int) (*SpellTooltip, error) {
	params := url.Values{}
	params.Set("dataEnv", "16")
	params.Set("lvl", "60")
	if defID > 0 {
		params.Set("def", strconv.Itoa(defID))
	}
	if rank > 0 {
		params.Set("rank", strconv.Itoa(rank))
	}
	endpoint := fmt.Sprintf("%s/forever/tooltip/spell/%d?%s", a.tooltipBaseURL, spellID, params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "NeedSim/1.0")
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wowhead status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTooltipBytes+1))
	if err != nil || len(body) == 0 || len(body) > maxTooltipBytes {
		return nil, fmt.Errorf("invalid wowhead spell tooltip payload")
	}
	var payload struct {
		Name    string `json:"name"`
		Icon    string `json:"icon"`
		Tooltip string `json:"tooltip"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.Error != "" || strings.TrimSpace(payload.Tooltip) == "" {
		return nil, fmt.Errorf("empty wowhead spell tooltip")
	}
	rows := parseWowheadTooltipHTML(payload.Tooltip)
	if len(rows) == 0 {
		return nil, fmt.Errorf("unparseable wowhead spell tooltip")
	}
	icon := strings.ToLower(strings.TrimSpace(payload.Icon))
	if !validIconName.MatchString(icon) {
		if meta, ok := worker.TalentSpellInfo(spellID); ok {
			icon = meta.Icon
		}
	}
	return &SpellTooltip{
		SpellID: spellID,
		Name:    payload.Name,
		Icon:    icon,
		IconURL: fmt.Sprintf("/api/v1/spells/%d/icon", spellID),
		Source:  "wowhead",
		Rows:    rows,
	}, nil
}

func (a *itemAssets) resolveIconName(ctx context.Context, itemID int) string {
	if icon := itemdata.Icon(itemID); validIconName.MatchString(icon) {
		return icon
	}
	a.mu.Lock()
	icon := a.discoveredIcons[itemID]
	a.mu.Unlock()
	if validIconName.MatchString(icon) {
		return icon
	}
	if a.disableRemote {
		return ""
	}
	// Fetching the Wowhead tooltip discovers the icon name for items whose icon was omitted in db.json.
	if tip := a.fetchOrLoadWowheadTooltip(ctx, itemID, 0, 0); tip != nil && validIconName.MatchString(tip.Icon) {
		return tip.Icon
	}
	return ""
}

func (a *itemAssets) loadIconBytes(ctx context.Context, iconName string) (cachedIcon, bool) {
	if !validIconName.MatchString(iconName) {
		return cachedIcon{}, false
	}
	for {
		a.mu.Lock()
		if cached, ok := a.iconBytes[iconName]; ok {
			a.mu.Unlock()
			return cached, true
		}
		if wait, busy := a.inFlightIcons[iconName]; busy {
			a.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return cachedIcon{}, false
			}
		}
		done := make(chan struct{})
		a.inFlightIcons[iconName] = done
		a.mu.Unlock()

		var loaded cachedIcon
		var ok bool
		if data, err := a.readDiskCache("icons", iconName+".jpg"); err == nil && len(data) > 0 {
			loaded, ok = cachedIcon{data: data, contentType: detectImageType(data)}, true
		} else if !a.disableRemote {
			if data, ct, err := a.fetchRemoteIcon(ctx, iconName); err == nil {
				loaded, ok = cachedIcon{data: data, contentType: ct}, true
				a.writeDiskCache("icons", iconName+".jpg", data)
			}
		}

		a.mu.Lock()
		if ok {
			a.iconBytes[iconName] = loaded
		}
		delete(a.inFlightIcons, iconName)
		close(done)
		a.mu.Unlock()
		return loaded, ok
	}
}

func (a *itemAssets) fetchRemoteIcon(ctx context.Context, iconName string) ([]byte, string, error) {
	endpoint := fmt.Sprintf("%s/medium/%s.jpg", a.iconBaseURL, iconName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "NeedSim/1.0")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxIconBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxIconBytes {
		return nil, "", fmt.Errorf("invalid icon payload")
	}
	ct := detectImageType(data)
	if ct == "" {
		return nil, "", fmt.Errorf("unsupported image type")
	}
	return data, ct, nil
}

func detectImageType(data []byte) string {
	ct := http.DetectContentType(data)
	switch ct {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return ct
	default:
		return ""
	}
}

func (a *itemAssets) loadTooltip(ctx context.Context, itemID, enchantID, suffixID int) *worker.ItemTooltip {
	if !a.disableRemote {
		if tip := a.fetchOrLoadWowheadTooltip(ctx, itemID, enchantID, suffixID); tip != nil {
			return tip
		}
	}
	if a.worker != nil {
		if tip, failure := a.worker.ItemTooltip(itemID, enchantID, suffixID); failure == nil && tip != nil {
			return tip
		}
	}
	// Minimal fallback when running without an engine (-no-engine) and offline.
	quality := itemdata.Quality(itemID)
	name := fmt.Sprintf("Item #%d", itemID)
	return &worker.ItemTooltip{
		ItemID:  itemID,
		Name:    name,
		Quality: quality,
		Icon:    itemdata.Icon(itemID),
		IconURL: fmt.Sprintf("/api/v1/items/%d/icon", itemID),
		Source:  "fallback",
		Rows: []worker.TooltipRow{
			{Left: []worker.TooltipSpan{{Text: name, Class: worker.QualityClass(quality) + " bold"}}},
		},
	}
}

func (a *itemAssets) fetchOrLoadWowheadTooltip(ctx context.Context, itemID, enchantID, suffixID int) *worker.ItemTooltip {
	key := fmt.Sprintf("%d_%d_%d", itemID, enchantID, suffixID)
	for {
		a.mu.Lock()
		if cached, ok := a.tooltips[key]; ok {
			a.mu.Unlock()
			return cached
		}
		if wait, busy := a.inFlightTips[key]; busy {
			a.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil
			}
		}
		done := make(chan struct{})
		a.inFlightTips[key] = done
		a.mu.Unlock()

		var loaded *worker.ItemTooltip
		if data, err := a.readDiskCache("tooltips", key+".json"); err == nil && len(data) > 0 {
			var parsed worker.ItemTooltip
			if json.Unmarshal(data, &parsed) == nil && len(parsed.Rows) > 0 {
				loaded = &parsed
			}
		}
		if loaded == nil {
			if tip, err := a.fetchWowheadTooltip(ctx, itemID, enchantID, suffixID); err == nil && tip != nil {
				loaded = tip
				if encoded, err := json.Marshal(tip); err == nil {
					a.writeDiskCache("tooltips", key+".json", encoded)
				}
			}
		}

		a.mu.Lock()
		if loaded != nil {
			a.tooltips[key] = loaded
			if validIconName.MatchString(loaded.Icon) {
				a.discoveredIcons[itemID] = loaded.Icon
			}
		}
		delete(a.inFlightTips, key)
		close(done)
		a.mu.Unlock()
		return loaded
	}
}

func (a *itemAssets) fetchWowheadTooltip(ctx context.Context, itemID, enchantID, suffixID int) (*worker.ItemTooltip, error) {
	params := url.Values{}
	params.Set("dataEnv", "16")
	params.Set("lvl", "60")
	if enchantID > 0 {
		params.Set("ench", strconv.Itoa(enchantID))
	}
	if suffixID != 0 {
		params.Set("bonus", strconv.Itoa(suffixID))
	}
	endpoint := fmt.Sprintf("%s/forever/tooltip/item/%d?%s", a.tooltipBaseURL, itemID, params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "NeedSim/1.0")
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wowhead status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTooltipBytes+1))
	if err != nil || len(body) == 0 || len(body) > maxTooltipBytes {
		return nil, fmt.Errorf("invalid wowhead tooltip payload")
	}
	var payload struct {
		Name    string `json:"name"`
		Quality int    `json:"quality"`
		Icon    string `json:"icon"`
		Tooltip string `json:"tooltip"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.Error != "" || strings.TrimSpace(payload.Tooltip) == "" {
		return nil, fmt.Errorf("empty wowhead tooltip")
	}
	rows := parseWowheadTooltipHTML(payload.Tooltip)
	if len(rows) == 0 {
		return nil, fmt.Errorf("unparseable wowhead tooltip")
	}
	quality := wowheadQualityNames[payload.Quality]
	if quality == "" {
		quality = itemdata.Quality(itemID)
	}
	icon := strings.ToLower(strings.TrimSpace(payload.Icon))
	if !validIconName.MatchString(icon) {
		icon = itemdata.Icon(itemID)
	}
	return &worker.ItemTooltip{
		ItemID:  itemID,
		Name:    payload.Name,
		Quality: quality,
		Icon:    icon,
		IconURL: fmt.Sprintf("/api/v1/items/%d/icon", itemID),
		Source:  "wowhead",
		Rows:    rows,
	}, nil
}

func (a *itemAssets) readDiskCache(subdir, name string) ([]byte, error) {
	if a.cacheDir == "" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(a.cacheDir, "item-cache", subdir, name))
}

func (a *itemAssets) writeDiskCache(subdir, name string, data []byte) {
	if a.cacheDir == "" || len(data) == 0 {
		return
	}
	dir := filepath.Join(a.cacheDir, "item-cache", subdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	_ = os.Rename(tmpName, filepath.Join(dir, name))
}

// allowedTooltipClasses restricts parsed CSS classes from Wowhead HTML to a strict visual allowlist.
var allowedTooltipClasses = map[string]bool{
	"q": true, "q0": true, "q1": true, "q2": true, "q3": true, "q4": true,
	"q5": true, "q6": true, "q7": true, "q8": true, "q9": true, "q10": true,
	"moneygold": true, "moneysilver": true, "moneycopper": true,
	"indent": true, "bold": true,
}

type styleFrame struct {
	tag   string
	class string
}

// parseWowheadTooltipHTML converts Wowhead's tooltip HTML snippet into safe, structured rows and styled spans.
// It never emits raw HTML: all tags are stripped and only allowlisted WoW color/money classes are preserved.
func parseWowheadTooltipHTML(raw string) []worker.TooltipRow {
	var rows []worker.TooltipRow
	var current worker.TooltipRow
	inRight := false
	tableDepth := 0
	pendingSpace := false
	var styles []styleFrame

	currentClass := func() string {
		var parts []string
		seen := map[string]bool{}
		for _, frame := range styles {
			for _, cls := range strings.Fields(frame.class) {
				if allowedTooltipClasses[cls] && !seen[cls] {
					seen[cls] = true
					parts = append(parts, cls)
				}
			}
		}
		return strings.Join(parts, " ")
	}

	flushRow := func() {
		trimRow(&current)
		if len(current.Left) == 0 && len(current.Right) == 0 {
			return
		}
		if pendingSpace && len(rows) > 0 {
			current.Space = true
		}
		pendingSpace = false
		rows = append(rows, current)
		current = worker.TooltipRow{}
		inRight = false
	}

	appendText := func(text string) {
		decoded := html.UnescapeString(text)
		decoded = strings.ReplaceAll(decoded, "\u00a0", " ")
		decoded = strings.ReplaceAll(decoded, "\r", "")
		decoded = strings.ReplaceAll(decoded, "\n", " ")
		if strings.TrimSpace(decoded) == "" {
			if decoded == "" {
				return
			}
			// Preserve a single inter-span space (e.g. between moneygold and moneysilver).
			target := &current.Left
			if inRight {
				target = &current.Right
			}
			if len(*target) > 0 && !strings.HasSuffix((*target)[len(*target)-1].Text, " ") {
				*target = append(*target, worker.TooltipSpan{Text: " "})
			}
			return
		}
		cls := currentClass()
		target := &current.Left
		if inRight {
			target = &current.Right
		}
		if len(*target) > 0 && (*target)[len(*target)-1].Class == cls {
			(*target)[len(*target)-1].Text += decoded
			return
		}
		*target = append(*target, worker.TooltipSpan{Text: decoded, Class: cls})
	}

	i := 0
	for i < len(raw) {
		if raw[i] != '<' {
			next := strings.IndexByte(raw[i:], '<')
			if next < 0 {
				appendText(raw[i:])
				break
			}
			appendText(raw[i : i+next])
			i += next
			continue
		}
		// HTML comment: <!-- ... -->
		if strings.HasPrefix(raw[i:], "<!--") {
			end := strings.Index(raw[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		end := strings.IndexByte(raw[i:], '>')
		if end < 0 {
			break
		}
		tagContent := strings.TrimSpace(raw[i+1 : i+end])
		i += end + 1
		if tagContent == "" {
			continue
		}
		closing := false
		if strings.HasPrefix(tagContent, "/") {
			closing = true
			tagContent = strings.TrimSpace(tagContent[1:])
		}
		selfClosing := strings.HasSuffix(tagContent, "/")
		if selfClosing {
			tagContent = strings.TrimSpace(strings.TrimSuffix(tagContent, "/"))
		}
		name, attrs := splitTag(tagContent)
		name = strings.ToLower(name)

		switch name {
		case "br":
			hadContent := len(current.Left) > 0 || len(current.Right) > 0
			flushRow()
			if !hadContent && len(rows) > 0 {
				pendingSpace = true
			}
		case "table":
			if !closing {
				flushRow()
				tableDepth++
			} else {
				flushRow()
				if tableDepth > 0 {
					tableDepth--
				}
			}
		case "tr":
			flushRow()
		case "td":
			if !closing {
				inRight = false
			}
		case "th":
			if !closing {
				inRight = tableDepth >= 2
			}
		case "div":
			if !closing {
				flushRow()
				cls := extractAttrClass(attrs)
				if strings.Contains(cls, "whtt-sellprice") && len(rows) > 0 {
					pendingSpace = true
				}
				if !selfClosing {
					styles = append(styles, styleFrame{tag: "div", class: filterClasses(cls)})
				}
			} else {
				flushRow()
				popStyle(&styles, "div")
			}
		case "b", "strong":
			if !closing && !selfClosing {
				cls := filterClasses(extractAttrClass(attrs))
				if cls == "" {
					cls = "bold"
				} else {
					cls += " bold"
				}
				styles = append(styles, styleFrame{tag: name, class: cls})
			} else if closing {
				popStyle(&styles, name)
			}
		case "span", "a", "em", "i":
			if !closing && !selfClosing {
				styles = append(styles, styleFrame{tag: name, class: filterClasses(extractAttrClass(attrs))})
			} else if closing {
				popStyle(&styles, name)
			}
		}
	}
	flushRow()
	return rows
}

func splitTag(content string) (string, string) {
	for i := 0; i < len(content); i++ {
		if content[i] == ' ' || content[i] == '\t' || content[i] == '\n' || content[i] == '\r' {
			return content[:i], strings.TrimSpace(content[i+1:])
		}
	}
	return content, ""
}

func extractAttrClass(attrs string) string {
	lower := strings.ToLower(attrs)
	idx := strings.Index(lower, "class=")
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(attrs[idx+len("class="):])
	if rest == "" {
		return ""
	}
	if rest[0] == '"' || rest[0] == '\'' {
		quote := rest[0]
		end := strings.IndexByte(rest[1:], quote)
		if end >= 0 {
			return rest[1 : 1+end]
		}
		return rest[1:]
	}
	if sp := strings.IndexAny(rest, " \t\n\r"); sp >= 0 {
		return rest[:sp]
	}
	return rest
}

func filterClasses(raw string) string {
	var kept []string
	for _, cls := range strings.Fields(raw) {
		if allowedTooltipClasses[cls] {
			kept = append(kept, cls)
		}
	}
	return strings.Join(kept, " ")
}

func popStyle(styles *[]styleFrame, tag string) {
	for i := len(*styles) - 1; i >= 0; i-- {
		if (*styles)[i].tag == tag {
			*styles = append((*styles)[:i], (*styles)[i+1:]...)
			return
		}
	}
}

func trimRow(row *worker.TooltipRow) {
	row.Left = trimSpans(row.Left)
	row.Right = trimSpans(row.Right)
}

func trimSpans(spans []worker.TooltipSpan) []worker.TooltipSpan {
	for len(spans) > 0 {
		spans[0].Text = strings.TrimLeft(spans[0].Text, " \t")
		if spans[0].Text == "" {
			spans = spans[1:]
			continue
		}
		break
	}
	for len(spans) > 0 {
		last := len(spans) - 1
		spans[last].Text = strings.TrimRight(spans[last].Text, " \t")
		if spans[last].Text == "" {
			spans = spans[:last]
			continue
		}
		break
	}
	return spans
}
