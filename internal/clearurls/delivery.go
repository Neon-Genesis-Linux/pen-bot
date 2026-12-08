// internal/clearurls/delivery.go

package clearurls

import (
	"context"
	"fmt"
	"unicode/utf16"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
)

func sendCleanedMessage(ctx context.Context, event *events.GuildMessageCreate, content string, _ []string) error {
	message := event.Message
	if !replaceableMessage(message) {
		return nil
	}

	replacement := fmt.Sprintf("%s sent a url, but we fixed it: %s", message.Author.Mention(), content)
	if len(utf16.Encode([]rune(replacement))) > 2000 {
		return nil
	}

	replaceable, err := stillReplaceable(ctx, event)
	if err != nil || !replaceable {
		return err
	}

	client := event.Client().Rest
	_, err = client.CreateMessage(event.ChannelID, discord.MessageCreate{
		Content:         replacement,
		AllowedMentions: &discord.AllowedMentions{},
	}, rest.WithCtx(ctx))
	if err != nil {
		return err
	}

	return client.DeleteMessage(event.ChannelID, event.MessageID, rest.WithCtx(ctx))
}
