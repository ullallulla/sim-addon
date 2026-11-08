package protocol_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"needsim/protocol"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../fixtures/warrior-request.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func changed(t *testing.T, mutate func(map[string]any)) []byte {
	t.Helper()
	var request map[string]any
	if err := json.Unmarshal(fixture(t), &request); err != nil {
		t.Fatal(err)
	}
	mutate(request)
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func object(parent map[string]any, name string) map[string]any {
	return parent[name].(map[string]any)
}

func TestFixtureAndRoundTrip(t *testing.T) {
	r, err := protocol.ReadRequest(bytes.NewReader(fixture(t)))
	if err != nil {
		t.Fatal(err)
	}
	if r.Character.Class != "WARRIOR" || r.Character.Equipment[protocol.Shirt].Status != "empty" {
		t.Fatalf("unexpected character or empty slot: %+v", r.Character)
	}
	encoded, marshalErr := json.Marshal(r)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if _, err := protocol.ReadRequest(bytes.NewReader(encoded)); err != nil {
		t.Fatalf("encoded request no longer validates: %v", err)
	}
	accepted := protocol.Accepted(r)
	if !accepted.Valid || accepted.SimulationAvailable {
		t.Fatalf("validation must not claim a sim ran: %+v", accepted)
	}
}

func TestSemanticValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
		code   string
		path   string
	}{
		{"future version with new fields", func(r map[string]any) { r["protocol_version"] = 2; r["new_field"] = true }, "unsupported_protocol_version", "protocol_version"},
		{"missing version", func(r map[string]any) { delete(r, "protocol_version") }, "invalid_request", ""},
		{"incomplete flag", func(r map[string]any) { object(r, "snapshot")["complete"] = false }, "incomplete_snapshot", ""},
		{"missing data despite complete flag", func(r map[string]any) { object(r, "snapshot")["missing_fields"] = []string{"character.talents"} }, "incomplete_snapshot", ""},
		{"missing completeness flag", func(r map[string]any) { delete(object(r, "snapshot"), "complete") }, "incomplete_snapshot", ""},
		{"unsupported feature", func(r map[string]any) {
			object(r, "snapshot")["unsupported_features"] = []string{"unknown_legacy_effect"}
		}, "unsupported_features", ""},
		{"missing slot", func(r map[string]any) { delete(object(object(r, "character"), "equipment"), "head") }, "invalid_request", "character.equipment.head"},
		{"unavailable is not empty", func(r map[string]any) {
			object(object(r, "character"), "equipment")["head"] = map[string]any{"status": "unavailable", "reason": "item_data_pending"}
		}, "incomplete_snapshot", ""},
		{"unavailable needs reason", func(r map[string]any) {
			object(object(r, "character"), "equipment")["head"] = map[string]any{"status": "unavailable"}
		}, "invalid_request", "character.equipment.head.reason"},
		{"empty cannot hide item", func(r map[string]any) {
			object(object(object(r, "character"), "equipment"), "head")["status"] = "empty"
		}, "invalid_request", "character.equipment.head.item"},
		{"equipped needs item", func(r map[string]any) { delete(object(object(object(r, "character"), "equipment"), "head"), "item") }, "invalid_request", "character.equipment.head.item"},
		{"unknown slot", func(r map[string]any) {
			object(object(r, "character"), "equipment")["extra_slot"] = map[string]any{"status": "empty"}
		}, "invalid_request", "character.equipment.extra_slot"},
		{"missing array is not none", func(r map[string]any) { delete(object(r, "character"), "professions") }, "invalid_request", "character.professions"},
		{"missing missing-fields list", func(r map[string]any) { delete(object(r, "snapshot"), "missing_fields") }, "invalid_request", "snapshot.missing_fields"},
		{"missing roll is not zero", func(r map[string]any) { delete(object(r, "trigger"), "roll_id") }, "invalid_request", "trigger.roll_id"},
		{"negative roll", func(r map[string]any) { object(r, "trigger")["roll_id"] = -1 }, "invalid_request", "trigger.roll_id"},
		{"wrong trigger", func(r map[string]any) { object(r, "trigger")["type"] = "greed" }, "invalid_request", "trigger.type"},
		{"wrong client", func(r map[string]any) { object(r, "client")["product"] = "wow_retail" }, "invalid_request", "client.product"},
		{"timestamp missing zone", func(r map[string]any) { r["captured_at"] = "2026-10-29T12:00:00" }, "invalid_request", "captured_at"},
		{"unsafe request identity", func(r map[string]any) { r["request_id"] = "../bad" }, "invalid_request", "request_id"},
		{"mismatched item link", func(r map[string]any) { object(object(r, "candidate"), "item")["id"] = 1 }, "invalid_request", "candidate.item.link"},
		{"negative enchant", func(r map[string]any) { object(object(r, "candidate"), "item")["enchant_id"] = -1 }, "invalid_request", "candidate.item.enchant_id"},
		{"unknown nested key", func(r map[string]any) { object(r, "character")["typo"] = true }, "invalid_request", "character.typo"},
		{"case alias", func(r map[string]any) { r["Request_ID"] = r["request_id"]; delete(r, "request_id") }, "invalid_request", "Request_ID"},
		{"duplicate talent node", func(r map[string]any) {
			c := object(r, "character")
			list := c["talents"].([]any)
			c["talents"] = append(list, list[0])
		}, "invalid_request", "character.talents[1]"},
		{"duplicate profession", func(r map[string]any) {
			c := object(r, "character")
			list := c["professions"].([]any)
			c["professions"] = append(list, list[0])
		}, "invalid_request", "character.professions[1]"},
		{"zero trait definition", func(r map[string]any) {
			object(r, "character")["talents"].([]any)[0].(map[string]any)["definition_id"] = 0
		}, "invalid_request", "character.talents[0]"},
		{"unknown trait source", func(r map[string]any) {
			object(r, "character")["talents"].([]any)[0].(map[string]any)["kind"] = "inactive"
		}, "invalid_request", "character.talents[0]"},
		{"missing learned Warrior option", func(r map[string]any) { object(r, "character")["warrior"] = map[string]any{} }, "invalid_request", "character.warrior.has_battle_shout_rank_7"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := protocol.ReadRequest(bytes.NewReader(changed(t, tt.mutate)))
			if err == nil || err.Code != tt.code {
				t.Fatalf("want %s, got %+v", tt.code, err)
			}
			if tt.path != "" {
				for _, issue := range err.Issues {
					if issue.Path == tt.path {
						return
					}
				}
				t.Fatalf("missing issue for %s: %+v", tt.path, err.Issues)
			}
		})
	}
}

func TestValidEdgeCases(t *testing.T) {
	tests := map[string]func(map[string]any){
		"explicit Sim button trigger": func(r map[string]any) { object(r, "trigger")["type"] = "sim" },
		"explicit roll zero":          func(r map[string]any) { object(r, "trigger")["roll_id"] = 0 },
		"full colored item hyperlink": func(r map[string]any) {
			object(object(r, "candidate"), "item")["link"] = "|cffa335ee|Hitem:14624:0:0:0:0:0:0:0:60|h[Fixture Chest]|h|r"
		},
		"live Forever quality-named crafted hyperlink": func(r map[string]any) {
			object(object(r, "candidate"), "item")["link"] = "|cnIQ3:|Hitem:14624::::::::60:1491::::::::Player-0000-0000000A:|h[Fixture Chest]|h|r"
		},
		"omitted optional enchant stays absent":               func(r map[string]any) { delete(object(object(r, "candidate"), "item"), "enchant_id") },
		"negative random suffix":                              func(r map[string]any) { object(object(r, "candidate"), "item")["random_suffix_id"] = -12 },
		"explicit empty talent list":                          func(r map[string]any) { object(r, "character")["talents"] = []any{} },
		"lower level is contract-valid, not engine-certified": func(r map[string]any) { object(r, "character")["level"] = 30 },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r, err := protocol.ReadRequest(bytes.NewReader(changed(t, mutate)))
			if err != nil {
				t.Fatal(err)
			}
			if name == "omitted optional enchant stays absent" && r.Candidate.Item.EnchantID != nil {
				t.Fatal("missing enchant metadata was defaulted")
			}
		})
	}
}

func TestMalformedAndBoundedJSON(t *testing.T) {
	good := string(fixture(t))
	tests := map[string]string{
		"empty":                "",
		"null":                 "null",
		"array root":           "[]",
		"truncated":            "{",
		"trailing document":    good + " {}",
		"trailing garbage":     good + "x",
		"duplicate key":        strings.Replace(good, `"protocol_version": 1`, `"protocol_version": 1, "protocol_version": 2`, 1),
		"nested duplicate key": strings.Replace(good, `"type": "need"`, `"type": "need", "type": "greed"`, 1),
		"null array":           strings.Replace(good, `"missing_fields": []`, `"missing_fields": null`, 1),
		"wrong field type":     strings.Replace(good, `"level": 60`, `"level": "60"`, 1),
		"too deep":             strings.Repeat("[", 34) + "0" + strings.Repeat("]", 34),
		"invalid UTF-8":        good + string([]byte{0xff}),
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := protocol.ReadRequest(strings.NewReader(data))
			if err == nil || err.Code != "invalid_json" {
				t.Fatalf("want invalid_json, got %+v", err)
			}
		})
	}
	_, err := protocol.ReadRequest(strings.NewReader(strings.Repeat(" ", protocol.MaxRequestBytes+1)))
	if err == nil || err.Code != "request_too_large" {
		t.Fatalf("want request_too_large, got %+v", err)
	}
}

func FuzzReadRequest(f *testing.F) {
	data, err := os.ReadFile("../fixtures/warrior-request.v1.json")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(data)
	f.Add([]byte(`{"protocol_version":1}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		request, err := protocol.ReadRequest(bytes.NewReader(data))
		if err == nil {
			if request == nil || request.Validate() != nil {
				t.Fatal("decoder accepted an invalid request")
			}
		} else if request != nil {
			t.Fatal("decoder returned a usable request on failure")
		}
	})
}
