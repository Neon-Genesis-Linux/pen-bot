// internal/clearurls/replacement.go

package clearurls

import (
	"context"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
)

func replaceableMessage(message discord.Message) bool {
	// Keep originals that carry content or context a text repost cannot preserve.
	return message.Type == discord.MessageTypeDefault && message.MessageReference == nil &&
		len(message.Attachments) == 0 && len(message.StickerItems) == 0 &&
		len(message.Components) == 0 && message.Poll == nil && message.Thread == nil &&
		!message.Pinned
}

func stillReplaceable(ctx context.Context, event *events.GuildMessageCreate) (bool, error) {
	message, err := event.Client().Rest.GetMessage(event.ChannelID, event.MessageID, rest.WithCtx(ctx))
	if err != nil || message == nil {
		return false, err
	}
	return message.Content == event.Message.Content && replaceableMessage(*message), nil
}
