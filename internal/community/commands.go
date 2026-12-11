// Package community provides community-facing slash commands, link cleaning
// and mention responses.
package community

import "github.com/Neon-Genesis-Linux/pen-bot/internal/community/clearurls"

// Register enables community commands and other modules before core.Start.
func Register() {
	// Slash commands.
	registerTldrCommands()
	registerTimezoneCommands()
	registerXkcdCommands()

	// Gateway listeners and other modules.
	clearurls.Register()
	registerMentionGreeting()
}
