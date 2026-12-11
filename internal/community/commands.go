// Package community provides the bot's community-facing commands and
// mention responses.
//
// Call Register before core.Start so the command definitions are synced and
// the listeners are created when the gateway opens.
package community

// Register adds the community commands and listeners to the bot. Call it
// before Start: a command is only synced to Discord if its definition is
// registered here, and a listener only runs if it is registered before the
// gateway opens. The ping command is owned by core, not here.
func Register() {
	registerXkcdCommands()
	registerTldrCommands()
	registerTimezoneCommands()
	registerMentionGreeting()
}
