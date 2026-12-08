// internal/community/clearurls/delivery.go

package clearurls

import (
	"context"
	"strings"
	"unicode/utf16"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
)

func sendCleanedMessage(ctx context.Context, event *events.GuildMessageCreate, _ string, links []string) error {
	const maxDescription = 4096

	var description strings.Builder
	length := 0
	for _, link := range links {
		line := "<" + link + ">\n"
		lineLength := len(utf16.Encode([]rune(line)))
		if length+lineLength > maxDescription {
			break
		}
		description.WriteString(line)
		length += lineLength
	}
	if length == 0 {
		return nil
	}

	embed := discord.NewEmbed().
		WithTitle("Cleaned URLs").
		WithDescription(description.String())

	_, err := event.Client().Rest.CreateMessage(event.ChannelID, discord.MessageCreate{
		Embeds:          []discord.Embed{embed},
		AllowedMentions: &discord.AllowedMentions{},
		MessageReference: &discord.MessageReference{
			Type:            discord.MessageReferenceTypeDefault,
			MessageID:       &event.MessageID,
			ChannelID:       &event.ChannelID,
			GuildID:         &event.GuildID,
			FailIfNotExists: true,
		},
	}, rest.WithCtx(ctx))
	return err
}
