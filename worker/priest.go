package worker

import (
	"encoding/json"

	"needsim/protocol"
	"needsim/worker/fixtures"
)

// The Shadow Priest's rotation is upstream's default build (ui/specs/priest/dps/defaults.siml), taken unchanged. Its
// armor and whether the priest starts in Shadowform are the options upstream's own suite sets; the export carries
// neither, so the template's are used and said in every result.
func priestTemplateOptions() map[string]any {
	var job Job
	if json.Unmarshal([]byte(fixtures.PriestShadow()), &job) != nil {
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

func priestOptions(protocol.Character) map[string]any {
	return priestTemplateOptions()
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

func priestAssumptions(c protocol.Character, _ *RunOptions, catalog *itemCatalog) []string {
	notes := []string{"The priest's Inner Fire and starting in Shadowform are upstream's test settings, not read from the game; Power Infusion and Shadowfiend are not used unless the shadow rotation casts them."}
	return append(notes, wandAssumption(c, catalog)...)
}
