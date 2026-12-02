package talents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTrees(t *testing.T, class, body string) string {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "ui", "sim", "talents", "trees")
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, class+".json"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return root
}

func tree(talents ...string) string {
	return `{"name":"T","talents":[` + strings.Join(talents, ",") + `]}`
}

func talent(definition, spell, row, column int, extra string) string {
	return `{"fancyName":"Talent ` + itoa(definition) + `","location":{"rowIdx":` + itoa(row) + `,"colIdx":` + itoa(column) + `},"spellId":` + itoa(spell) +
		`,"definitionId":` + itoa(definition) + `,"maxPoints":3` + extra + `}`
}

func itoa(n int) string { data, _ := json.Marshal(n); return string(data) }

func TestGenerateKeepsEngineOrderAndPrerequisites(t *testing.T) {
	body := "[" + tree(talent(10, 1, 0, 1, ""), talent(11, 2, 1, 0, `,"prereqLocation":{"rowIdx":0,"colIdx":1}`)) + "," + tree(talent(12, 3, 0, 0, "")) + "," + tree() + "]"
	root := writeTrees(t, "mage", body)
	dbDir := filepath.Join(root, "assets", "database")
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dbDir, "db.json"), []byte(`{"spellIcons":[{"id":1,"icon":"spell_frost_bolt"},{"id":2,"icon":"SPELL_FIRE_BOLT"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	data, err := Generate(root, "rev", "mage")
	if err != nil {
		t.Fatal(err)
	}
	var mapping Mapping
	if err := json.Unmarshal(data, &mapping); err != nil {
		t.Fatal(err)
	}
	if mapping.Revision != "rev" || len(mapping.Trees) != 3 || len(mapping.TreeNames) != 3 || mapping.TreeNames[0] != "T" ||
		len(mapping.Trees[0]) != 2 || mapping.Trees[0][0].DefinitionID != 10 || mapping.Trees[0][0].Name != "Talent 10" ||
		mapping.Trees[0][0].Icon != "spell_frost_bolt" || mapping.Trees[0][1].Icon != "spell_fire_bolt" ||
		mapping.Trees[0][1].Prerequisite == nil || mapping.Trees[0][1].Prerequisite.Row != 0 || mapping.Trees[0][1].MaxRank != 3 || mapping.SourceSHA256 == "" {
		t.Fatalf("unexpected mapping: %+v", mapping)
	}
}

func TestGenerateRefusesToEmitAHole(t *testing.T) {
	for name, body := range map[string]string{
		"missing definition id": "[" + tree(talent(0, 1, 0, 0, "")) + "," + tree() + "," + tree() + "]",
		"missing spell id":      "[" + tree(talent(10, 0, 0, 0, "")) + "," + tree() + "," + tree() + "]",
		"duplicate definition":  "[" + tree(talent(10, 1, 0, 0, ""), talent(10, 2, 0, 1, "")) + "," + tree() + "," + tree() + "]",
		"no location":           "[" + tree(`{"spellId":1,"definitionId":9,"maxPoints":3}`) + "," + tree() + "," + tree() + "]",
		"two trees":             "[" + tree() + "," + tree() + "]",
	} {
		if _, err := Generate(writeTrees(t, "mage", body), "rev", "mage"); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, err := Generate(t.TempDir(), "rev", "mage"); err == nil {
		t.Fatal("a missing source file was accepted")
	}
}
