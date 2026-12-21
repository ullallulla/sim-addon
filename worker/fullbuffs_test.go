package worker

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"

	"needsim/worker/fixtures"
	"needsim/worker/refgen"
)

// upstreamFullBuffs applies the buffs and debuffs upstream's test suite calls "FullBuffs"
// (sim/core/test_utils.go), valued entries included, as its settings generator does.
func upstreamFullBuffsInput(input map[string]any) {
	raid := input["raid"].(map[string]any)
	party := raid["parties"].([]any)[0].(map[string]any)
	player := party["players"].([]any)[0].(map[string]any)
	truthy := func(names ...string) map[string]any {
		out := map[string]any{}
		for _, name := range names {
			out[name] = true
		}
		return out
	}
	raidBuffs := truthy("arcaneIntellect", "powerWordFortitude", "prayerOfSpirit", "markOfTheWild", "shadowProtection",
		"windfuryTotem", "trueshotAura", "leaderOfThePack", "moonkinAura")
	for _, name := range []string{"battleShout", "graceOfAirTotem", "strengthOfEarthTotem"} {
		raidBuffs[name] = 1
	}
	partyBuffs := truthy("bloodPact", "devotionAura", "retributionAura", "concentrationAura")
	for _, name := range []string{"atieshDruid", "atieshMage", "atieshPriest", "atieshWarlock", "manaTideTotems"} {
		partyBuffs[name] = 1
	}
	partyBuffs["manaSpringTotem"] = "TristateEffectImproved"
	raid["buffs"], party["buffs"] = raidBuffs, partyBuffs
	individual := truthy("greaterBlessingOfKings", "thorns")
	individual["greaterBlessingOfWisdom"], individual["greaterBlessingOfMight"] = 1, 1
	player["buffs"] = individual
	raid["debuffs"] = truthy("judgementOfWisdom", "judgementOfLight", "curseOfElements", "giftOfArthas", "exposeArmor", "faerieFire",
		"sunderArmor", "curseOfRecklessness", "huntersMark", "demoralizingRoar", "thunderClap", "insectSwarm", "scorpidSting")
	raid["debuffs"].(map[string]any)["judgementOfTheCrusader"] = "TristateEffectRegular"
	input["encounter"].(map[string]any)["executeProportion35"] = 0.35
}

// defaultsBuffsInput applies the raid buffs, party buffs, debuffs and individual buffs from an upstream
// defaults.siml file, for specs whose upstream test suite passes those into FullBuffs instead of core.Full*Buffs.
func defaultsBuffsInput(t *testing.T, runner *Runner, simlPath string, input map[string]any) {
	t.Helper()
	raw, _, err := refgen.ReadSIML(runner.manifest.BinaryPath, runner.manifest.SourcePath, simlPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	raid := input["raid"].(map[string]any)
	party := raid["parties"].([]any)[0].(map[string]any)
	player := party["players"].([]any)[0].(map[string]any)
	if v, ok := parsed["raidBuffs"]; ok {
		raid["buffs"] = v
	}
	if v, ok := parsed["partyBuffs"]; ok {
		party["buffs"] = v
	}
	if v, ok := parsed["debuffs"]; ok {
		raid["debuffs"] = v
	}
	if parsedPlayer, ok := parsed["player"].(map[string]any); ok {
		if v, ok := parsedPlayer["buffs"]; ok {
			player["buffs"] = v
		}
	}
	input["encounter"].(map[string]any)["executeProportion35"] = 0.35
}

// Each template's consumables, with upstream's full buffs, reproduce the DPS upstream recorded for the
// FullBuffs ShortSingleTarget run of that setup (20 iterations, 60 s, seed 101): the consumables are
// the part no no-buffs line could check.
func TestReferenceConsumablesReproduceUpstreamFullBuffsRuns(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to compare with upstream's recorded full-buffs results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for name, tt := range map[string]struct {
		fixture   string
		buffsSIML string
		dps       float64
	}{
		"rogue (Orc, muti, default talents)":  {fixtures.Rogue(), "", 1128.85713},
		"hunter default APL":                  {fixtures.Hunter("default"), "", 854.21313},
		"warrior arms":                        {fixtures.WarriorArms(), "", 682.51824},
		"warrior fury_2h":                     {fixtures.WarriorFury2H(), "", 603.29770},
		"mage arcane":                         {fixtures.Mage("arcane"), "", 965.03101},
		"mage ffb":                            {fixtures.Mage("ffb"), "", 942.00305},
		"mage deepFire":                       {fixtures.Mage("deepFire"), "", 1018.82512},
		"mage frost":                          {fixtures.Mage("frost"), "", 917.48159},
		"balance druid (Night Elf, default)":  {fixtures.DruidBalance(), "ui/specs/druid/balance/defaults.siml", 1046.80544},
		"warlock aff_wrack":                   {fixtures.Warlock("aff_wrack"), "", 1052.11236},
		"warlock demo_fire_brand":             {fixtures.Warlock("demo_fire_brand"), "", 1014.01874},
		"warlock demo_shadow_brand":           {fixtures.Warlock("demo_shadow_brand"), "", 1019.84946},
		"warlock destro":                      {fixtures.Warlock("destro"), "", 1030.08570},
		"warlock sm_ruin":                     {fixtures.Warlock("sm_ruin"), "", 930.28435},
	} {
		var job Job
		if err := json.Unmarshal([]byte(tt.fixture), &job); err != nil {
			t.Fatal(err)
		}
		var input map[string]any
		_ = json.Unmarshal(job.Input, &input)
		if tt.buffsSIML != "" {
			defaultsBuffsInput(t, runner, tt.buffsSIML, input)
		} else {
			upstreamFullBuffsInput(input)
		}
		input["simOptions"].(map[string]any)["iterations"] = 20
		job.Input, _ = json.Marshal(input)
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", name, failure)
		}
		if math.Abs(result.DPS-tt.dps) > 0.00001 {
			t.Errorf("%s: DPS %.5f, upstream recorded %.5f", name, result.DPS, tt.dps)
		}
	}
}
