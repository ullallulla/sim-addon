package worker

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"needsim/worker/schema"
)

func TestRunOptionsAreCheckedAgainstTheEnginesOwnSwitches(t *testing.T) {
	revision := pinnedRevision(t)
	normalized, failure := (&RunOptions{RaidBuffs: []string{"windfuryTotem", "arcaneIntellect", "windfuryTotem"}, Debuffs: []string{"sunderArmor"}}).Normalize(revision)
	if failure != nil || strings.Join(normalized.RaidBuffs, ",") != "arcaneIntellect,windfuryTotem" {
		t.Fatalf("sorted and deduplicated: %+v %+v", normalized, failure)
	}
	if empty, failure := (&RunOptions{}).Normalize(revision); empty != nil || failure != nil {
		t.Fatalf("no options change nothing: %+v %+v", empty, failure)
	}
	for name, options := range map[string]RunOptions{
		"an unknown buff":          {RaidBuffs: []string{"notABuff"}},
		"a valued field":           {PartyBuffs: []string{"manaSpringTotem"}},
		"a buff in the wrong list": {RaidBuffs: []string{"sunderArmor"}},
		"a negative length":        {DurationSeconds: -1},
		"too long a fight":         {DurationSeconds: MaxEncounterSeconds + 1},
		"too few iterations":       {Iterations: 2},
		"too many iterations":      {Iterations: MaxIterations + 1},
	} {
		options := options
		if _, failure := options.Normalize(revision); failure == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestRunOptionChoicesAreTheEnginesBoolSwitches(t *testing.T) {
	choices, failure := RunOptionChoices(pinnedRevision(t))
	if failure != nil {
		t.Fatal(failure)
	}
	for _, group := range []string{"raid_buffs", "party_buffs", "individual_buffs", "debuffs"} {
		if len(choices.Groups[group]) == 0 {
			t.Fatalf("%s has no switches", group)
		}
		for _, name := range choices.Groups[group] {
			action := choices.BuffActions[name]
			if (action.SpellID > 0) == (action.ItemID > 0) {
				t.Errorf("%s.%s needs exactly one spell or item for its tooltip", group, name)
			}
		}
	}
	for _, valued := range []string{"manaSpringTotem", "stoneskinTotem", "thornsSpellPower", "retributionAuraSpellPower", "battleShout"} {
		for group, names := range choices.Groups {
			for _, name := range names {
				if name == valued {
					t.Errorf("%s in %s is a valued field, not a switch", valued, group)
				}
			}
		}
	}
	if len(choices.Packages) == 0 || choices.Packages[0].Options.IsZero() {
		t.Fatal("the buff package is missing")
	}
}

// Options land in the native request, and a conversion without them is unchanged.
func TestRunOptionsAreAppliedToTheNativeJob(t *testing.T) {
	runner, request := hunterRunner(t)
	plain, failure := runner.ConvertExport(request, hunterSettings("default"))
	if failure != nil {
		t.Fatal(failure)
	}
	settings := hunterSettings("default")
	settings.Options = &RunOptions{DurationSeconds: 180, Iterations: 250, RaidBuffs: []string{"windfuryTotem"}, PartyBuffs: []string{"bloodPact"},
		IndividualBuffs: []string{"greaterBlessingOfKings"}, Debuffs: []string{"sunderArmor"}}
	job, failure := runner.ConvertExport(request, settings)
	if failure != nil {
		t.Fatalf("%v %+v", failure, failure.Issues)
	}
	var native struct {
		Raid struct {
			Buffs   map[string]bool `json:"buffs"`
			Debuffs map[string]bool `json:"debuffs"`
			Parties []struct {
				Buffs   map[string]bool `json:"buffs"`
				Players []struct {
					Buffs map[string]bool `json:"buffs"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
		Encounter  struct{ Duration float64 } `json:"encounter"`
		SimOptions struct{ Iterations int }   `json:"simOptions"`
	}
	if err := json.Unmarshal(job.Input, &native); err != nil {
		t.Fatal(err)
	}
	party := native.Raid.Parties[0]
	if native.Encounter.Duration != 180 || native.SimOptions.Iterations != 250 || !native.Raid.Buffs["windfuryTotem"] ||
		!party.Buffs["bloodPact"] || !party.Players[0].Buffs["greaterBlessingOfKings"] || !native.Raid.Debuffs["sunderArmor"] {
		t.Fatalf("options did not reach the native request: %s", job.Input)
	}
	if string(plain.Input) == string(job.Input) {
		t.Fatal("options changed nothing")
	}
	again, _ := runner.ConvertExport(request, hunterSettings("default"))
	if string(again.Input) != string(plain.Input) {
		t.Fatal("converting without options must stay the same")
	}
	bad := hunterSettings("default")
	bad.Options = &RunOptions{Debuffs: []string{"nope"}}
	if _, failure := runner.ConvertExport(request, bad); failure == nil || failure.Code != "unsupported_export_settings" {
		t.Fatalf("an unknown switch must be refused: %+v", failure)
	}
}

// The engine honours them: buffs raise DPS, and the fight length and iterations change the run.
func TestRealRunOptionsChangeTheSimulation(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to run the options through the engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	run := func(options *RunOptions) *Result {
		settings := hunterSettings("default")
		settings.Options = options
		job, failure := runner.ConvertExport(hunterExportRequest(t), settings)
		if failure != nil {
			t.Fatalf("%v %+v", failure, failure.Issues)
		}
		result, failure := runner.Run(ctx, job)
		if failure != nil {
			t.Fatalf("%+v", failure)
		}
		return result
	}
	base := run(nil)
	full, _ := upstreamFullBuffs.Normalize(runner.manifest.Revision)
	buffed := run(full)
	if buffed.DPS <= base.DPS {
		t.Fatalf("buffs did not raise DPS: %.1f without, %.1f with", base.DPS, buffed.DPS)
	}
	longer := run(&RunOptions{DurationSeconds: 180, Iterations: 200})
	if longer.Iterations != 200 || longer.DPS == base.DPS {
		t.Fatalf("fight length and iterations did not apply: %+v", longer)
	}
	t.Logf("no options %.1f; engine test-suite buffs %.1f; 180 s, 200 iterations %.1f", base.DPS, buffed.DPS, longer.DPS)
}

func TestAmmoOptionNamesOnlyTheEnginesArrows(t *testing.T) {
	revision := pinnedRevision(t)
	if ok, failure := (&RunOptions{Ammo: "RoughArrow"}).Normalize(revision); failure != nil || ok.Ammo != "RoughArrow" {
		t.Fatalf("%+v %+v", ok, failure)
	}
	for _, ammo := range []string{"LightShot", "AmmoNone", "roughArrow"} {
		if _, failure := (&RunOptions{Ammo: ammo}).Normalize(revision); failure == nil {
			t.Errorf("%q is not an engine arrow", ammo)
		}
	}
	runner, request := hunterRunner(t)
	settings := hunterSettings("default")
	settings.Options = &RunOptions{Ammo: "SharpArrow"}
	job, failure := runner.ConvertExport(request, settings)
	if failure != nil {
		t.Fatal(failure)
	}
	if !strings.Contains(string(nativePlayerFields(t, job.Input)["hunter"]), `"ammo":"SharpArrow"`) {
		t.Fatalf("the chosen arrow did not replace the reported one: %s", nativePlayerFields(t, job.Input)["hunter"])
	}
	choices, _ := RunOptionChoices(revision)
	if len(choices.Arrows) != len(arrowsByItemID) || choices.Arrows[0] != "SwiftfeatherArrow" {
		t.Fatalf("arrow choices %v", choices.Arrows)
	}
	for _, name := range choices.Arrows {
		found := false
		for _, known := range arrowsByItemID {
			found = found || known == name
		}
		if !found {
			t.Errorf("%s is not in the item table", name)
		}
	}
}

// Neither buff package has Salvation, which cuts a tank's threat: upstream's FullBuffs and tank buffs have been the
// same since engine 2990867, with the totems and the blessings of Might and Wisdom as rank buffs.
func TestBuffPackagesFollowUpstreamFullBuffs(t *testing.T) {
	choices, failure := RunOptionChoices(pinnedRevision(t))
	if failure != nil || len(choices.Packages) != 2 {
		t.Fatalf("%+v %+v", choices, failure)
	}
	for _, pack := range choices.Packages {
		if got := strings.Join(pack.Options.IndividualBuffs, ","); got != "greaterBlessingOfKings,greaterBlessingOfMight,greaterBlessingOfWisdom,thorns" {
			t.Errorf("%s: individual buffs %s", pack.Name, got)
		}
		if !slices.Contains(pack.Options.RaidBuffs, "graceOfAirTotem") || !slices.Contains(pack.Options.RaidBuffs, "arcaneIntellect") {
			t.Errorf("%s: raid buffs %v", pack.Name, pack.Options.RaidBuffs)
		}
	}
}

// The rank buffs are int32 fields of the pinned schema (a bump that turns them back into switches, or renames them,
// fails here), are offered as switches, and set rank 1, the trainer's top rank, as upstream's FullBuffs does.
func TestRankBuffsAreOfferedAsSwitchesThatSetRankOne(t *testing.T) {
	revision := pinnedRevision(t)
	choices, failure := RunOptionChoices(revision)
	if failure != nil {
		t.Fatal(failure)
	}
	for message, names := range rankBuffs {
		numbers, err := schema.Int32Fields(revision, message)
		if err != nil {
			t.Fatal(err)
		}
		group := map[string]string{"RaidBuffs": "raid_buffs", "IndividualBuffs": "individual_buffs"}[message]
		for name := range names {
			if !slices.Contains(numbers, name) {
				t.Errorf("%s.%s is not an int32 field of the pinned schema", message, name)
			}
			if !slices.Contains(choices.Groups[group], name) {
				t.Errorf("%s is not offered in %s", name, group)
			}
		}
	}
	options, failure := (&RunOptions{RaidBuffs: []string{"graceOfAirTotem", "windfuryTotem"}, IndividualBuffs: []string{"greaterBlessingOfMight"}}).Normalize(revision)
	if failure != nil {
		t.Fatal(failure)
	}
	player := map[string]any{}
	input := map[string]any{"encounter": map[string]any{}, "simOptions": map[string]any{},
		"raid": map[string]any{"parties": []any{map[string]any{"players": []any{player}}}}}
	options.apply(input)
	raid := input["raid"].(map[string]any)["buffs"].(map[string]any)
	if raid["graceOfAirTotem"] != 1 || raid["windfuryTotem"] != true || player["buffs"].(map[string]any)["greaterBlessingOfMight"] != 1 {
		t.Fatalf("raid %v, individual %v", raid, player["buffs"])
	}
}

// The tristate buffs are offered as switches only while they are TristateEffect fields of the pinned schema (a bump
// that turns them back into bools or renames them leaves them a plain switch or drops them, and fails here), and set
// the regular effect, as upstream's FullDebuffs does.
func TestTristateBuffsAreOfferedAsSwitchesThatSetTheRegularEffect(t *testing.T) {
	revision := pinnedRevision(t)
	choices, failure := RunOptionChoices(revision)
	if failure != nil {
		t.Fatal(failure)
	}
	for message, names := range tristateBuffs {
		plain, err := schema.SwitchFields(revision, message, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		group := map[string]string{"RaidBuffs": "raid_buffs", "PartyBuffs": "party_buffs", "IndividualBuffs": "individual_buffs", "Debuffs": "debuffs"}[message]
		for name := range names {
			if slices.Contains(plain, name) {
				t.Errorf("%s.%s is a plain switch in the pinned schema, not a TristateEffect", message, name)
			}
			if !slices.Contains(choices.Groups[group], name) {
				t.Errorf("%s is not offered in %s", name, group)
			}
		}
	}
	options, failure := (&RunOptions{Debuffs: []string{"judgementOfTheCrusader", "sunderArmor"}}).Normalize(revision)
	if failure != nil {
		t.Fatal(failure)
	}
	input := map[string]any{"encounter": map[string]any{}, "simOptions": map[string]any{},
		"raid": map[string]any{"parties": []any{map[string]any{"players": []any{map[string]any{}}}}}}
	options.apply(input)
	debuffs := input["raid"].(map[string]any)["debuffs"].(map[string]any)
	if debuffs["judgementOfTheCrusader"] != "TristateEffectRegular" || debuffs["sunderArmor"] != true {
		t.Fatalf("debuffs %v", debuffs)
	}
}

// The switches are served in the engine message's own field order, which keeps related buffs together on the
// dashboard; the rank buffs sit where their fields are.
func TestBuffSwitchesFollowTheSchemaOrder(t *testing.T) {
	choices, failure := RunOptionChoices(pinnedRevision(t))
	if failure != nil {
		t.Fatal(failure)
	}
	raid := choices.Groups["raid_buffs"]
	if len(raid) < 3 || raid[0] != "arcaneIntellect" || slices.IsSorted(raid) {
		t.Fatalf("raid buffs not in field order: %v", raid)
	}
	at := func(name string) int { return slices.Index(raid, name) }
	if at("strengthOfEarthTotem") < 0 || at("graceOfAirTotem") != at("strengthOfEarthTotem")+1 {
		t.Fatalf("the totems are not where their fields are: %v", raid)
	}
}
