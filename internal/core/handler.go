// Package core owns the process-wide state and startup of the bot.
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

// RegisterEventListener adds a gateway listener that receives Start's context.
// Call it before Start and register any intents the listener requires.
func RegisterEventListener[Event bot.Event](handle func(context.Context, Event)) {
	eventListeners = append(eventListeners, func(ctx context.Context) bot.EventListener {
		return bot.NewListenerFunc(func(event Event) {
			handle(ctx, event)
		})
	})
}

// RegisterIntents adds gateway intents before Start. Repeated intents are safe.
func RegisterIntents(intents ...gateway.Intents) {
	requiredIntents = requiredIntents.Add(intents...)
}
