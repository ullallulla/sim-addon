package worker

import (
	"encoding/json"

	"needsim/protocol"
)

// A Balance Druid has no learned choice to collect: the engine's only option is whom a gifted
// Innervate goes to, and the references leave it empty (Innervate on the druid itself).
func balanceDruidOptions(protocol.Character) map[string]any {
	return map[string]any{"options": map[string]any{"classOptions": map[string]any{}}}
}

func validateBalanceDruidOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["balanceDruid"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Balance Druid options.classOptions must be present.")
	}
	return nil
}

func balanceDruidAssumptions(c protocol.Character, _ *RunOptions, _ *itemCatalog) []string {
	return []string{"Innervate is assumed to be cast on the druid itself, with no gifted target."}
}
