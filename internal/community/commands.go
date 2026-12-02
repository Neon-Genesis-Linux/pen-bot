// Package community provides the bot's community-facing slash commands.
//
// Call Register before core.Start so the command definitions are synced and
// the handlers are routed when the gateway opens.
package community

// Register adds the community slash commands to the bot's command list and
// routes their handlers. Call it before Start: a command is only synced to
// Discord if its definition is registered here, and only answered if a handler
// is routed for it. The ping command is owned by core, not here.
func Register() {
	registerXkcdCommands()
	registerTldrCommands()
	registerTimezoneCommands()
	registerSnippetCommands()
}
