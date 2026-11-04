package worker

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"needsim/worker/fixtures"
	"needsim/worker/schema"
)

func fakeNames(kind string, id int) string { return kind + "-" + itoa(id) }

func TestAbilitiesCountOnlyDamageToTheEncounterTargetsAndIncludePets(t *testing.T) {
	// Unit 0 is the enemy, unit 1 the player (a self-damaging explosive lands there), units 2 and 3 pets.
	data := []byte(`{"avgIterationDuration":10,"encounterMetrics":{"targets":[{"unitIndex":0}]},"raidMetrics":{"parties":[{"players":[{
	 "name":"P","actions":[
	  {"id":{"spellId":100,"rank":3},"targets":[{"unitIndex":0,"casts":20,"hits":14,"crits":6,"misses":2,"damage":1000},{"unitIndex":1,"damage":300}]},
	  {"id":{"itemId":55},"targets":[{"unitIndex":0,"casts":2,"damage":500},{"unitIndex":1,"damage":9999}]},
	  {"id":{"otherId":"OtherActionAttack","tag":14},"targets":[{"unitIndex":0,"casts":40,"hits":30,"crits":8,"misses":2,"damage":2000}]},
	  {"id":{"otherId":"OtherActionAttack","tag":15},"targets":[{"unitIndex":0,"casts":40,"damage":1500}]},
	  {"id":{"spellId":200},"targets":[{"unitIndex":0,"casts":0,"damage":0}]},
	  {"id":{"spellId":300},"targets":[{"unitIndex":0,"casts":10,"damage":0}]}
	 ],
	 "pets":[{"name":"Raptor","actions":[{"id":{"spellId":100},"targets":[{"unitIndex":0,"casts":10,"damage":400}]}]}]}]}]}}`)
	abilities := abilitiesFrom(data, 2, fakeNames)
	byName := map[string]Ability{}
	for _, ability := range abilities {
		byName[ability.Source+"/"+ability.Name] = ability
	}
	// 1000 damage over 2 iterations of 10 seconds is 50 DPS; the 300 on the player is not counted.
	spell := byName["/spell-100 (rank 3)"]
	if spell.DPS != 50 || spell.Casts != 10 || spell.Crits != 3 || spell.Misses != 1 {
		t.Fatalf("spell %+v", spell)
	}
	if byName["/item-55"].DPS != 25 || byName["/Melee attack (main hand)"].DPS != 100 || byName["/Melee attack (off hand)"].DPS != 75 {
		t.Fatalf("items and swings: %+v", byName)
	}
	if byName["Raptor/spell-100"].DPS != 20 {
		t.Fatalf("a pet's ability is its own row: %+v", byName)
	}
	if _, kept := byName["/spell-200"]; kept {
		t.Fatal("an ability that never fired and did nothing must be left out")
	}
	if _, kept := byName["/spell-300"]; !kept {
		t.Fatal("an ability that was cast but did no damage (a buff) still appears")
	}
	total := 0.0
	for _, ability := range abilities {
		total += ability.DPS
	}
	if total != 50+25+100+75+20 {
		t.Fatalf("the rows must add up to the DPS the engine reports: %.1f", total)
	}
	for i := 1; i < len(abilities); i++ {
		if abilities[i].DPS > abilities[i-1].DPS {
			t.Fatal("abilities are listed largest first")
		}
	}
}

func TestAbilitiesTolerateAnUnreadableResult(t *testing.T) {
	for _, data := range []string{``, `{}`, `{"avgIterationDuration":0}`, `{"avgIterationDuration":5,"raidMetrics":{"parties":[]}}`} {
		if got := abilitiesFrom([]byte(data), 100, fakeNames); got != nil {
			t.Errorf("%q gave %+v", data, got)
		}
	}
}

// Against the real engine, the rows add up to the reported DPS and carry real names.
func TestRealAbilityBreakdownAddsUpAndIsNamed(t *testing.T) {
	cache := os.Getenv("NEEDSIM_ENGINE_CACHE")
	if cache == "" {
		t.Skip("set NEEDSIM_ENGINE_CACHE to read a real ability breakdown")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner, failure := New(ctx, Config{CacheDir: cache})
	if failure != nil {
		t.Fatal(failure)
	}
	for name, source := range map[string]string{"hunter": hunterFixtureText("melee"), "rogue": rogueFixtureText(), "warrior fury": furyFixtureText()} {
		var job Job
		if err := json.Unmarshal([]byte(source), &job); err != nil {
			t.Fatal(err)
		}
		result, failure := runner.Run(ctx, &job)
		if failure != nil {
			t.Fatalf("%s: %+v", name, failure)
		}
		total := 0.0
		for _, ability := range result.Abilities {
			total += ability.DPS
			if strings.HasPrefix(ability.Name, "Spell ") || strings.HasPrefix(ability.Name, "Item ") {
				t.Errorf("%s: %q has no name", name, ability.Name)
			}
		}
		if len(result.Abilities) == 0 || math.Abs(total-result.DPS) > 0.01*result.DPS {
			t.Fatalf("%s: abilities add up to %.2f, the run reports %.2f", name, total, result.DPS)
		}
		var lines []string
		for _, ability := range result.Abilities[:min(5, len(result.Abilities))] {
			lines = append(lines, ability.Source+"/"+ability.Name+" "+itoa(int(ability.DPS)))
		}
		t.Logf("%s: DPS %.1f = %.1f over %d rows; top: %s", name, result.DPS, total, len(result.Abilities), strings.Join(lines, "; "))
	}
}

func hunterFixtureText(apl string) string { return fixtures.Hunter(apl) }
func rogueFixtureText() string            { return fixtures.Rogue() }
func furyFixtureText() string             { return fixtures.WarriorFury() }

// Every OtherAction value of the pinned engine reads as words in a breakdown, never as the engine's identifier:
// a bump that adds one fails here until it is worded.
func TestEveryOtherActionHasAName(t *testing.T) {
	names, err := schema.EnumNames(pinnedRevision(t), "OtherAction")
	if err != nil {
		t.Fatal(err)
	}
	if len(names) < 10 {
		t.Fatalf("only %d OtherAction values in the schema: %v", len(names), names)
	}
	for _, id := range names {
		name := otherActionName(id, 0)
		if strings.HasPrefix(name, "OtherAction") || name == "" {
			t.Errorf("%s reads as %q", id, name)
		}
		if _, worded := otherActionNames[id]; !worded && id != "OtherActionAttack" && id != "OtherActionShoot" && id != "OtherActionPet" && id != "OtherActionNone" {
			t.Errorf("%s has no wording of its own (it would show as %q)", id, name)
		}
	}
	if got := wordsFromIdentifier("ManaGain"); got != "Mana gain" {
		t.Errorf("fallback wording %q", got)
	}
}
