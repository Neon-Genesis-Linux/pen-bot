// internal/clearurls/delivery.go

package clearurls

import (
	"context"
	"errors"
	"sync"
	"unicode/utf16"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

const webhookName = "Pen Bot ClearURLs"

var webhookMu sync.Mutex

func sendCleanedMessage(ctx context.Context, event *events.GuildMessageCreate, content string, _ []string) error {
	message := event.Message
	if !replaceableMessage(message) || len(utf16.Encode([]rune(content))) > 2000 {
		return nil
	}

	channelID, threadID, err := webhookChannel(ctx, event)
	if err != nil {
		return err
	}

	client := event.Client()
	webhook, err := findWebhook(ctx, client, channelID)
	if err != nil {
		return err
	}

	replaceable, err := stillReplaceable(ctx, event)
	if err != nil || !replaceable {
		return err
	}

	name := message.Author.EffectiveName()
	avatar := message.Author.EffectiveAvatarURL()
	if message.Member != nil {
		member := *message.Member
		member.User = message.Author
		member.GuildID = event.GuildID
		name = member.EffectiveName()
		avatar = member.EffectiveAvatarURL()
	}

	posted, err := client.Rest.CreateWebhookMessage(webhook.ID(), webhook.Token, discord.WebhookMessageCreate{
		Content:         content,
		Username:        name,
		AvatarURL:       avatar,
		AllowedMentions: &discord.AllowedMentions{},
	}, rest.CreateWebhookMessageParams{
		Wait:     true,
		ThreadID: threadID,
	}, rest.WithCtx(ctx))
	if err != nil || posted == nil {
		// REST errors for webhook execution can contain the token in the URL.
		return errors.New("webhook message was not confirmed by Discord")
	}

	return client.Rest.DeleteMessage(event.ChannelID, event.MessageID, rest.WithCtx(ctx))
}

func webhookChannel(ctx context.Context, event *events.GuildMessageCreate) (snowflake.ID, snowflake.ID, error) {
	channel, cached := event.Channel()
	var resolved discord.Channel = channel
	if !cached {
		var err error
		resolved, err = event.Client().Rest.GetChannel(event.ChannelID, rest.WithCtx(ctx))
		if err != nil {
			return 0, 0, err
		}
	}

	if thread, ok := resolved.(discord.GuildThread); ok {
		if parent := thread.ParentID(); parent != nil {
			return *parent, event.ChannelID, nil
		}
		return 0, 0, errors.New("ClearURLs webhook thread has no parent channel")
	}
	return event.ChannelID, 0, nil
}

func findWebhook(ctx context.Context, client *bot.Client, channelID snowflake.ID) (*discord.IncomingWebhook, error) {
	// Serialize lookup and creation so simultaneous messages reuse one webhook.
	webhookMu.Lock()
	defer webhookMu.Unlock()

	webhooks, err := client.Rest.GetWebhooks(channelID, rest.WithCtx(ctx))
	if err != nil {
		return nil, err
	}

	for _, candidate := range webhooks {
		webhook, ok := candidate.(discord.IncomingWebhook)
		if ok && webhook.Name() == webhookName && webhook.Token != "" &&
			webhook.User != nil && webhook.User.ID == client.ID() {
			return &webhook, nil
		}
	}

	webhook, err := client.Rest.CreateWebhook(channelID, discord.WebhookCreate{
		Name: webhookName,
	}, rest.WithCtx(ctx))
	if err != nil {
		return nil, err
	}
	if webhook == nil || webhook.Token == "" {
		return nil, errors.New("webhook token missing from Discord response")
	}
	return webhook, nil
}
