// Package core owns the process-wide state and startup of the bot.
//
// It holds the command definitions, handlers and gateway intents that Start
// reads once at startup. Packages add to that state before Start runs; see
// RegisterCommands, Mux and RegisterIntents.
package core

import (
	"context"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
)

var (
	router          = handler.New()
	commandDefs     []discord.ApplicationCommandCreate
	requiredIntents gateway.Intents
	eventListeners  []func(context.Context) bot.EventListener
)

// RegisterEventListener adds a gateway listener factory. Its context is
// cancelled when the bot shuts down.
func RegisterEventListener(create func(context.Context) bot.EventListener) {
	eventListeners = append(eventListeners, create)
}

// Mux returns the global interaction router used to register command handlers.
func Mux() *handler.Mux {
	return router
}

// RegisterCommands appends application command definitions to the set Start
// syncs. A definition with no handler routed for it reaches Discord and does
// nothing.
func RegisterCommands(cmds ...discord.ApplicationCommandCreate) {
	commandDefs = append(commandDefs, cmds...)
}

func commandsForGuildSync(commands []discord.ApplicationCommandCreate) []discord.ApplicationCommandCreate {
	guildCommands := make([]discord.ApplicationCommandCreate, 0, len(commands))
	for _, command := range commands {
		// Discord supports contexts and installation types only for global commands.
		switch value := command.(type) {
		case discord.SlashCommandCreate:
			value.Contexts = nil
			value.IntegrationTypes = nil
			command = value
		case discord.MessageCommandCreate:
			value.Contexts = nil
			value.IntegrationTypes = nil
			command = value
		}
		guildCommands = append(guildCommands, command)
	}
	return guildCommands
}

// RegisterIntents adds the given gateway intents to the set Start requests
// when identifying with Discord. Adding is cumulative, so two calls accumulate
// rather than replace. The zero value requests none, which leaves the guild
// cache empty and stops message events, though interaction events are not gated
// on intents and arrive either way.
func RegisterIntents(intents ...gateway.Intents) {
	requiredIntents = requiredIntents.Add(intents...)
}
