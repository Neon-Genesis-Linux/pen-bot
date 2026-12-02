package core

import (
	"encoding/json"
	"testing"

	"github.com/disgoorg/disgo/discord"
)

func TestCommandsForGuildSyncOmitsGlobalOnlyFields(t *testing.T) {
	commands := []discord.ApplicationCommandCreate{
		discord.SlashCommandCreate{
			Name:             "snippet",
			Description:      "Share snippets",
			Contexts:         []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			IntegrationTypes: []discord.ApplicationIntegrationType{discord.ApplicationIntegrationTypeGuildInstall},
		},
		discord.MessageCommandCreate{
			Name:             "Save as snippet",
			Contexts:         []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			IntegrationTypes: []discord.ApplicationIntegrationType{discord.ApplicationIntegrationTypeGuildInstall},
		},
	}
	for _, tc := range []struct {
		name     string
		commands []discord.ApplicationCommandCreate
		want     bool
	}{
		{name: "guild", commands: commandsForGuildSync(commands), want: false},
		{name: "global", commands: commands, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, command := range tc.commands {
				payload, err := json.Marshal(command)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(payload, &fields); err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"contexts", "integration_types"} {
					if _, ok := fields[key]; ok != tc.want {
						t.Errorf("field %q present = %v, want %v: %s", key, ok, tc.want, payload)
					}
				}
			}
		})
	}
}
