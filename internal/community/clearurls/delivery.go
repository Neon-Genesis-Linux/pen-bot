package clearurls

import (
	"context"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
)

func sendCleanedMessage(ctx context.Context, event *events.GuildMessageCreate, links []string) error {
	var description strings.Builder
	length := 0
	truncated := false
	for _, link := range links {
		// Angle brackets keep each link from expanding into a second embed.
		line := "<" + link + ">\n"
		prefix, lineLength := core.UTF16Prefix(line, core.EmbedDescriptionLimit-length)
		if len(prefix) < len(line) {
			truncated = true
			break
		}
		description.WriteString(line)
		length += lineLength
	}
	if length == 0 {
		return nil
	}
	if truncated && length < core.EmbedDescriptionLimit {
		description.WriteString("…")
	}

	embed := discord.NewEmbed().
		WithTitle("Cleaned URLs").
		WithDescription(description.String())

	_, err := event.Client().Rest.CreateMessage(event.ChannelID, discord.MessageCreate{
		Embeds: []discord.Embed{embed},
		AllowedMentions: &discord.AllowedMentions{
			Parse:       []discord.AllowedMentionType{},
			RepliedUser: false,
		},
		MessageReference: &discord.MessageReference{
			Type:      discord.MessageReferenceTypeDefault,
			MessageID: &event.MessageID,
			ChannelID: &event.ChannelID,
			GuildID:   &event.GuildID,
			// Only reply while the source message exists; a detached
			// "Cleaned URLs" embed would lose its context.
			FailIfNotExists: true,
		},
	}, rest.WithCtx(ctx))
	return err
}
