package worker

import (
	"encoding/json"

	"needsim/protocol"
	"needsim/worker/fixtures"
)

// The Shadow Priest's rotations are upstream's build files (testing and smite_testing), each taken unchanged. Their
// armor and whether the priest starts in Shadowform are the options upstream's own suite sets; the export carries
// neither, so the template's are used and said in every result.
func priestTemplateOptions(rotation string) map[string]any {
	var job Job
	if json.Unmarshal([]byte(fixtures.Priest(rotation)), &job) != nil {
		return nil
	}
	var input struct {
		Raid struct {
			Parties []struct {
				Players []struct {
					DpsPriest map[string]any `json:"dpsPriest"`
				} `json:"players"`
			} `json:"parties"`
		} `json:"raid"`
	}
	if json.Unmarshal(job.Input, &input) != nil || len(input.Raid.Parties) == 0 || len(input.Raid.Parties[0].Players) == 0 {
		return nil
	}
	return input.Raid.Parties[0].Players[0].DpsPriest
}

func priestOptions(rotation string) func(protocol.Character) map[string]any {
	return func(protocol.Character) map[string]any { return priestTemplateOptions(rotation) }
}

func validatePriestOptions(player map[string]json.RawMessage) *protocol.Error {
	var options struct {
		Options *struct {
			ClassOptions *json.RawMessage `json:"classOptions"`
		} `json:"options"`
	}
	if json.Unmarshal(player["dpsPriest"], &options) != nil || options.Options == nil || options.Options.ClassOptions == nil {
		return problem("invalid_native_input", "Shadow Priest options.classOptions must be present.")
	}
	return nil
}

func priestAssumptions(rotation string) func(protocol.Character, *RunOptions, *itemCatalog) []string {
	return func(c protocol.Character, _ *RunOptions, catalog *itemCatalog) []string {
		notes := []string{"The priest's Inner Fire and starting in Shadowform are upstream's test settings, not read from the game; Power Infusion and Shadowfiend are not used unless the " + rotation + " rotation casts them."}
		return append(notes, wandAssumption(c, catalog)...)
	}
}
