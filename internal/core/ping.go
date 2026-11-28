package core

import (
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
)

// Register adds the ping command to the set Start syncs and routes its handler.
//
// Call it before Start, alongside community.Register and moderation.Register:
// Start reads the command definitions once when it syncs them, so a command
// registered afterwards is never synced and never answers.
func Register() {
	RegisterCommands(
		discord.SlashCommandCreate{
			Name:        "ping",
			Description: "Show the bot's gateway latency",
		},
	)
	Mux().SlashCommand("/ping", handlePing)
}

// handlePing replies with an embed reporting the gateway heartbeat latency.
//
// The bot's gateway is available for every interaction, so its latency is
// always reported and never needs a nil check here.
func handlePing(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	latency := e.Client().Gateway.Latency()
	embed := discord.NewEmbed().
		WithTitle("Ping").
		WithDescription(fmt.Sprintf("Gateway latency: %s", formatLatency(latency))).
		WithColor(0x96a8c8)
	return e.CreateMessage(discord.MessageCreate{
		Embeds: []discord.Embed{embed},
	})
}
