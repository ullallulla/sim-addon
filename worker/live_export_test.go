package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"needsim/protocol"
)

// A real export copied from the live Forever client (1.60.1, build 70790), with
// the character GUID replaced. See fixtures/live/README.md.
const liveExport = "../fixtures/live/forever-1.60.1-70790-warrior-level13.json"

// The level-13 export must be refused for its level, never for its links.
func TestLiveForeverExportLinksAreAccepted(t *testing.T) {
	data, err := os.ReadFile(liveExport)
	if err != nil {
		t.Fatal(err)
	}
	if _, failure := protocol.ReadRequest(bytes.NewReader(data)); failure != nil {
		for _, issue := range failure.Issues {
			if strings.HasSuffix(issue.Path, ".link") {
				t.Fatalf("live link refused: %+v", issue)
			}
		}
	}
	var raw struct {
		Character struct {
			Level     int `json:"level"`
			Equipment map[string]struct {
				Status string        `json:"status"`
				Item   protocol.Item `json:"item"`
			} `json:"equipment"`
		} `json:"character"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	equipped := 0
	for slot, entry := range raw.Character.Equipment {
		if entry.Status != "equipped" {
			continue
		}
		equipped++
		// Links carry the viewer's level in field 8; a level-60 character's say 60.
		prefix, payload, found := strings.Cut(entry.Item.Link, "|Hitem:")
		fields := strings.SplitN(payload, ":", 10)
		if !found || len(fields) < 10 || fields[8] != strconv.Itoa(raw.Character.Level) {
			t.Fatalf("%s: unexpected live link layout %q", slot, entry.Item.Link)
		}
		fields[8] = "60"
		item := entry.Item
		item.Link = prefix + "|Hitem:" + strings.Join(fields, ":")
		spec, failure := convertItem(item, slot)
		if failure != nil {
			t.Fatalf("%s: %s refused: %v", slot, item.Link, failure)
		}
		if spec["id"] != item.ID || spec["enchant"] != 0 || spec["randomSuffix"] != 0 {
			t.Fatalf("%s: %v", slot, spec)
		}
	}
	if equipped != 11 {
		t.Fatalf("only %d equipped items in the live export", equipped)
	}
}

// A real level-60 Forever 1.60.1 (build 71139) Warrior /needsim bags export
// (character GUID anonymized), featuring ContentTuningID (modifier 28) on
// dungeon drops, bonus-ID random suffixes (13179, 13015), Legacy talents,
// equipped shirt/tabard, and crafted/enchanted gear.
const liveLevel60WarriorBagsExport = `{"addon_version":"0.1.0-dev","candidate":{},"captured_at":"2026-11-30T11:25:22Z","character":{"bag_items":[{"id":2901,"link":"\u007ccnIQ1:\u007cHitem:2901::::::::60:1491::14:::::::\u007ch[Mining Pick]\u007ch\u007cr"},{"id":5956,"link":"\u007ccnIQ1:\u007cHitem:5956::::::::60:1491::14:::::::\u007ch[Blacksmith Hammer]\u007ch\u007cr"},{"id":276403,"link":"\u007ccnIQ3:\u007cHitem:276403::::::::60:1491::1::1:28:5251:::::\u007ch[Scarlet Bonebreaker]\u007ch\u007cr"},{"id":18696,"link":"\u007ccnIQ3:\u007cHitem:18696::::::::60:1491::1:::::::\u007ch[Intricately Runed Shield]\u007ch\u007cr"},{"id":280766,"link":"\u007ccnIQ2:\u007cHitem:280766::::::::60:1491::11:::::::\u007ch[Satchel of Potions]\u007ch\u007cr"},{"id":14023,"link":"\u007ccnIQ3:\u007cHitem:14023::::::::60:1491::11:::::::\u007ch[Barov Peasant Caller]\u007ch\u007cr"},{"id":14503,"link":"\u007ccnIQ3:\u007cHitem:14503::::::::60:1491::1:::::::\u007ch[Death's Clutch]\u007ch\u007cr"},{"id":13258,"link":"\u007ccnIQ3:\u007cHitem:13258::::::::60:1491::1:1:13179:1:28:5239:::::\u007ch[Slaghide Gauntlets of Frost Protection]\u007ch\u007cr"},{"id":18737,"link":"\u007ccnIQ3:\u007cHitem:18737::::::::60:1491::1:::::::\u007ch[Bone Slicing Hatchet]\u007ch\u007cr"},{"id":20521,"link":"\u007ccnIQ3:\u007cHitem:20521::::::::60:1491::11:::::::\u007ch[Fury Visor]\u007ch\u007cr"},{"id":13401,"link":"\u007ccnIQ3:\u007cHitem:13401::::::::60:1491::1::1:28:5251:::::\u007ch[The Cruel Hand of Timmy]\u007ch\u007cr"},{"id":9640,"link":"\u007ccnIQ3:\u007cHitem:9640::::::::60:1491::1:1:13015:1:28:5255:::::\u007ch[Vice Grips of the Bear]\u007ch\u007cr"},{"id":13544,"link":"\u007ccnIQ2:\u007cHitem:13544::::::::60:1491::11:::::::\u007ch[Spectral Essence]\u007ch\u007cr"},{"enchant_id":464,"id":250546,"link":"\u007ccnIQ3:\u007cHitem:250546:464:::::::60:1491::::::::Player-0000-0000000B:\u007ch[Officer's Boots]\u007ch\u007cr"},{"id":17759,"link":"\u007ccnIQ2:\u007cHitem:17759::::::::60:1491::11:::::::\u007ch[Mark of Resolution]\u007ch\u007cr"},{"id":17774,"link":"\u007ccnIQ2:\u007cHitem:17774::::::::60:1491::11:::::::\u007ch[Mark of the Chosen]\u007ch\u007cr"},{"id":20130,"link":"\u007ccnIQ3:\u007cHitem:20130::::::::60:1491::11:::::::\u007ch[Diamond Flask]\u007ch\u007cr"},{"id":13209,"link":"\u007ccnIQ3:\u007cHitem:13209::::::::60:1491::11:::::::\u007ch[Seal of the Dawn]\u007ch\u007cr"},{"id":274648,"link":"\u007ccnIQ3:\u007cHitem:274648::::::::60:1491::1::1:28:5255:::::\u007ch[The Desert Rose]\u007ch\u007cr"}],"class":"WARRIOR","equipment":{"back":{"item":{"id":11626,"link":"\u007ccnIQ3:\u007cHitem:11626::::::::60:1491::1::1:28:5238:::::\u007ch[Blackveil Cape]\u007ch\u007cr"},"status":"equipped"},"chest":{"item":{"enchant_id":8487,"id":10775,"link":"\u007ccnIQ3:\u007cHitem:10775:8487:::::::60:1491::1::1:28:5245:::::\u007ch[Carapace of Tuten'kash]\u007ch\u007cr"},"status":"equipped"},"feet":{"item":{"enchant_id":464,"id":16734,"link":"\u007ccnIQ3:\u007cHitem:16734:464:::::::60:1491::1::1:28:5248:::::\u007ch[Boots of Valor]\u007ch\u007cr"},"status":"equipped"},"finger1":{"item":{"id":12548,"link":"\u007ccnIQ3:\u007cHitem:12548::::::::60:1491::11:::::::\u007ch[Magni's Will]\u007ch\u007cr"},"status":"equipped"},"finger2":{"item":{"id":273032,"link":"\u007ccnIQ3:\u007cHitem:273032::::::::60:1491::1::1:28:4512:::::\u007ch[Bonebinder's Signet]\u007ch\u007cr"},"status":"equipped"},"hands":{"item":{"id":14525,"link":"\u007ccnIQ3:\u007cHitem:14525::::::::60:1491::1:::::::\u007ch[Boneclenched Gauntlets]\u007ch\u007cr"},"status":"equipped"},"head":{"item":{"id":22411,"link":"\u007ccnIQ3:\u007cHitem:22411::::::::60:1491::1:::::::\u007ch[Helm of the Executioner]\u007ch\u007cr"},"status":"equipped"},"legs":{"item":{"id":11802,"link":"\u007ccnIQ3:\u007cHitem:11802::::::::60:1491::1::1:28:5238:::::\u007ch[Lavacrest Leggings]\u007ch\u007cr"},"status":"equipped"},"main_hand":{"item":{"id":17705,"link":"\u007ccnIQ3:\u007cHitem:17705::::::::60:1491::11:::::::\u007ch[Thrash Blade]\u007ch\u007cr"},"status":"equipped"},"neck":{"item":{"id":276740,"link":"\u007ccnIQ3:\u007cHitem:276740::::::::60:1491::1::1:28:6061:::::\u007ch[Sentimental Locket]\u007ch\u007cr"},"status":"equipped"},"off_hand":{"item":{"id":15806,"link":"\u007ccnIQ3:\u007cHitem:15806::::::::60:1491::11:::::::\u007ch[Mirah's Song]\u007ch\u007cr"},"status":"equipped"},"ranged":{"item":{"id":274292,"link":"\u007ccnIQ3:\u007cHitem:274292::::::::60:1491::1::1:28:5247:::::\u007ch[Houndmaster Boomerang]\u007ch\u007cr"},"status":"equipped"},"shirt":{"item":{"id":38,"link":"\u007ccnIQ1:\u007cHitem:38::::::::60:1491::75:::::::\u007ch[Recruit's Shirt]\u007ch\u007cr"},"status":"equipped"},"shoulder":{"item":{"id":20517,"link":"\u007ccnIQ3:\u007cHitem:20517::::::::60:1491::11:::::::\u007ch[Razorsteel Shoulders]\u007ch\u007cr"},"status":"equipped"},"tabard":{"item":{"id":275042,"link":"\u007ccnIQ1:\u007cHitem:275042::::::::60:1491::11:::::::\u007ch[Farholde Keep Tabard]\u007ch\u007cr"},"status":"equipped"},"trinket1":{"item":{"id":11122,"link":"\u007ccnIQ2:\u007cHitem:11122::::::::60:1491::11:::::::\u007ch[Carrot on a Stick]\u007ch\u007cr"},"status":"equipped"},"trinket2":{"item":{"id":270275,"link":"\u007ccnIQ2:\u007cHitem:270275::::::::60:1491::11:::::::\u007ch[Cleansed Vilebranch Medallion]\u007ch\u007cr"},"status":"equipped"},"waist":{"item":{"id":276742,"link":"\u007ccnIQ3:\u007cHitem:276742::::::::60:1491::1::1:28:6061:::::\u007ch[Girdle of Extracted Answers]\u007ch\u007cr"},"status":"equipped"},"wrist":{"item":{"id":17746,"link":"\u007ccnIQ3:\u007cHitem:17746::::::::60:1491::1::1:28:5243:::::\u007ch[Noxxion's Shackles]\u007ch\u007cr"},"status":"equipped"}},"faction":"alliance","id":"Player-0000-0000000B","level":60,"professions":[{"id":164,"rank":256},{"id":186,"rank":300}],"race_id":1,"talents":[{"definition_id":135458,"kind":"class","node_id":105927,"rank":1,"spell_id":12328,"tree_id":1117},{"definition_id":135459,"kind":"class","node_id":105928,"rank":3,"spell_id":12319,"tree_id":1117},{"definition_id":135461,"kind":"class","node_id":105930,"rank":1,"spell_id":23881,"tree_id":1117},{"definition_id":135462,"kind":"class","node_id":105931,"rank":4,"spell_id":12317,"tree_id":1117},{"definition_id":135463,"kind":"class","node_id":105932,"rank":2,"spell_id":20502,"tree_id":1117},{"definition_id":135464,"kind":"class","node_id":105933,"rank":5,"spell_id":23584,"tree_id":1117},{"definition_id":135468,"kind":"class","node_id":105937,"rank":5,"spell_id":12322,"tree_id":1117},{"definition_id":135470,"kind":"class","node_id":105939,"rank":5,"spell_id":12320,"tree_id":1117},{"definition_id":135478,"kind":"class","node_id":105947,"rank":2,"spell_id":16493,"tree_id":1117},{"definition_id":135481,"kind":"class","node_id":105950,"rank":3,"spell_id":12834,"tree_id":1117},{"definition_id":135482,"kind":"class","node_id":105951,"rank":1,"spell_id":12296,"tree_id":1117},{"definition_id":135483,"kind":"class","node_id":105952,"rank":2,"spell_id":12290,"tree_id":1117},{"definition_id":135484,"kind":"class","node_id":105953,"rank":3,"spell_id":1323963,"tree_id":1117},{"definition_id":135485,"kind":"class","node_id":105954,"rank":3,"spell_id":12295,"tree_id":1117},{"definition_id":135487,"kind":"class","node_id":105956,"rank":3,"spell_id":12286,"tree_id":1117},{"definition_id":135489,"kind":"class","node_id":105958,"rank":3,"spell_id":12282,"tree_id":1117},{"definition_id":135508,"kind":"class","node_id":105977,"rank":2,"spell_id":1310315,"tree_id":1117},{"definition_id":135509,"kind":"class","node_id":105978,"rank":2,"spell_id":20500,"tree_id":1117},{"definition_id":145966,"kind":"class","node_id":113636,"rank":1,"spell_id":1329555,"tree_id":1117},{"definition_id":141607,"kind":"legacy","node_id":110284,"rank":1,"spell_id":1225469,"tree_id":1187},{"definition_id":141606,"kind":"legacy","node_id":110286,"rank":2,"spell_id":1225459,"tree_id":1187},{"definition_id":141613,"kind":"legacy","node_id":110289,"rank":3,"spell_id":1225457,"tree_id":1187},{"definition_id":141604,"kind":"legacy","node_id":110290,"rank":5,"spell_id":1225451,"tree_id":1187},{"definition_id":141630,"kind":"legacy","node_id":110313,"rank":3,"spell_id":1225499,"tree_id":1189}],"warrior":{"has_battle_shout_rank_7":false},"weapon_skills":[{"id":43,"rank":299},{"id":44,"rank":235},{"id":45,"rank":1},{"id":54,"rank":299},{"id":55,"rank":136},{"id":136,"rank":88},{"id":160,"rank":151},{"id":173,"rank":198},{"id":176,"rank":261},{"id":226,"rank":1}]},"client":{"build":71139,"interface":16001,"product":"wow_forever","version":"1.60.1"},"protocol_version":1,"request_id":"ns-1796037228-14705479451-40d00552-15bc2d88-4","session_id":"ns-1796037228-14705479451-40d00552-15bc2d88","snapshot":{"complete":true,"missing_fields":[],"unsupported_features":[]},"trigger":{"roll_id":0,"type":"bags"}}`

func TestLiveLevel60WarriorBagsExportConvertsAndOptimizes(t *testing.T) {
	req, readErr := protocol.ReadRequest(strings.NewReader(liveLevel60WarriorBagsExport))
	if readErr != nil {
		t.Fatalf("ReadRequest failed: %+v", readErr)
	}
	runner := realEngineRunner(t)

	inspected, err := runner.InspectExport(req)
	if err != nil {
		t.Fatalf("InspectExport failed: %+v", err)
	}
	bagByID := map[int]InspectedBagItem{}
	for _, b := range inspected.BagItems {
		bagByID[b.Item.ItemID] = b
	}
	if got := bagByID[13258]; !got.Equippable || got.RandomSuffixID != 13179 || got.RandomSuffixName != "of Frost Protection" {
		t.Fatalf("expected suffixed Slaghide Gauntlets (13179): %+v", got)
	}
	if got := bagByID[9640]; !got.Equippable || got.RandomSuffixID != 13015 || got.RandomSuffixName != "of the Bear" {
		t.Fatalf("expected suffixed Vice Grips (13015): %+v", got)
	}
	if got := bagByID[250546]; !got.Equippable || got.EnchantID != 464 {
		t.Fatalf("expected enchanted Officer's Boots (464): %+v", got)
	}
	if got := bagByID[13401]; !got.Equippable {
		t.Fatalf("expected untrained Fist Weapon (The Cruel Hand of Timmy) to be equippable with default 300 skill: %+v", got)
	}

	settings := ExportSettings{Rotation: "fury", Preset: "unbuffed-v1", Options: &RunOptions{Iterations: 50}}
	converted, err := runner.ConvertExport(req, settings)
	if err != nil {
		t.Fatalf("ConvertExport failed: %+v", err)
	}
	var convertedInput map[string]any
	if err := json.Unmarshal(converted.Input, &convertedInput); err != nil {
		t.Fatalf("unmarshal converted input: %v", err)
	}
	convertedPlayer := convertedInput["raid"].(map[string]any)["parties"].([]any)[0].(map[string]any)["players"].([]any)[0].(map[string]any)
	for _, raw := range convertedPlayer["weaponSkills"].([]any) {
		entry := raw.(map[string]any)
		if entry["value"] != float64(300) {
			t.Fatalf("expected base weapon skill %v to default to 300, got %v", entry["skill"], entry["value"])
		}
	}

	bulkReq := &BulkRequest{
		Export:     req,
		Settings:   settings,
		TopResults: 5,
		Items: []BulkItemChoice{
			{ItemID: 9640, RandomSuffixID: 13015},
			{ItemID: 20521},
			{ItemID: 250546, EnchantID: 464},
			{ItemID: 20130},
		},
	}
	if !runner.Info().BulkAvailable {
		return
	}
	est, err := runner.EstimateBulk(context.Background(), bulkReq)
	if err != nil {
		t.Fatalf("EstimateBulk failed: %+v", err)
	}
	if est.Combinations <= 1 {
		t.Fatalf("expected multiple combinations, got %+v", est)
	}
	bulkReq.Items = []BulkItemChoice{
		{ItemID: 9640, RandomSuffixID: 13015},
		{ItemID: 250546, EnchantID: 464},
	}
	res, err := runner.RunBulk(context.Background(), bulkReq, nil)
	if err != nil {
		t.Fatalf("RunBulk failed: %+v", err)
	}
	if len(res.TopResults) == 0 || res.BaselineDPS <= 0 {
		t.Fatalf("unexpected RunBulk result: %+v", res)
	}
	foundLegacyNote := false
	for _, note := range res.Assumptions {
		if strings.Contains(note, "Legacy tree") {
			foundLegacyNote = true
		}
	}
	if !foundLegacyNote {
		t.Fatalf("expected legacy talents assumption note, got %v", res.Assumptions)
	}
}
