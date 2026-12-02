package community

import (
	"fmt"
	"strings"

	"github.com/disgoorg/disgo/discord"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

const (
	snippetBlue   = 0x3498DB
	snippetOrange = 0xE67E22
	snippetGreen  = 0x2ECC71
	snippetRed    = 0xE74C3C
)

func snippetEmbed(snippet db.Snippet, color int) discord.Embed {
	status := "Unlocked"
	if snippet.Locked {
		status = "Locked"
	}
	tags := "None"
	if len(snippet.Tags) > 0 {
		tags = strings.Join(snippet.Tags, ", ")
	}
	aliases := "None"
	if len(snippet.Aliases) > 0 {
		aliases = strings.Join(snippet.Aliases, ", ")
	}
	return discord.NewEmbed().WithTitle(snippet.Name).WithDescription(snippet.Content).WithColor(color).
		AddField("Owner", fmt.Sprintf("<@%s>", snippet.OwnerID), true).
		AddField("Status", status, true).
		AddField("Tags", tags, false).
		WithFooterText("Aliases: " + aliases)
}

func snippetNotice(text string, color int) discord.Embed {
	return discord.NewEmbed().WithDescription(text).WithColor(color)
}

func snippetPostMessage(snippet db.Snippet) discord.MessageCreate {
	return discord.MessageCreate{Embeds: []discord.Embed{snippetEmbed(snippet, snippetBlue)}, AllowedMentions: &snippetNoMentions}
}

// Explicitly replace controls when a view changes; nil means clear the old ones.
func snippetEmbedUpdate(content string, embed discord.Embed, controls []discord.LayoutComponent) discord.MessageUpdate {
	if controls == nil {
		controls = []discord.LayoutComponent{}
	}
	return discord.MessageUpdate{
		Content: &content, Embeds: &[]discord.Embed{embed}, Components: &controls, AllowedMentions: &snippetNoMentions,
	}
}
