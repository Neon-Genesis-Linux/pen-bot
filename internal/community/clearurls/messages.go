// internal/community/clearurls/messages.go

package clearurls

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
)

var (
	linkPattern = regexp.MustCompile("(?i)https?://[^\\s<>\x60|\"\\p{Z}]+")
	catalog     catalogCache
)

// Register enables ClearURLs for guild messages. Call it before core.Start.
func Register() {
	core.RegisterIntents(
		gateway.IntentGuildMessages,
		gateway.IntentMessageContent,
	)
	core.RegisterEventListener(handleMessage)
}

func handleMessage(ctx context.Context, event *events.GuildMessageCreate) {
	message := event.Message
	if message.Author.Bot || message.WebhookID != nil || !linkPattern.MatchString(message.Content) {
		return
	}

	// The gateway dispatches listeners synchronously.
	go processMessage(ctx, event)
}

func processMessage(ctx context.Context, event *events.GuildMessageCreate) {
	providers := catalog.get(ctx)
	if len(providers) == 0 {
		return
	}

	content, links := cleanMessage(providers, event.Message.Content)
	if len(links) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := sendCleanedMessage(ctx, event, content, links); err != nil {
		slog.Warn("could not deliver cleaned URLs", "channel_id", event.ChannelID, "message_id", event.MessageID, "error", err)
	}
}

func cleanMessage(providers []provider, content string) (string, []string) {
	var links []string
	cleaned := linkPattern.ReplaceAllStringFunc(content, func(match string) string {
		link := trimLink(match)
		replacement := cleanURL(providers, link)
		if replacement == link {
			return match
		}

		links = append(links, replacement)
		return replacement + strings.TrimPrefix(match, link)
	})
	return cleaned, links
}

func trimLink(link string) string {
	for {
		trimmed := strings.TrimRight(link, ".,!?;:'*_~")
		if strings.HasSuffix(trimmed, ")") && strings.Count(trimmed, ")") > strings.Count(trimmed, "(") {
			trimmed = strings.TrimSuffix(trimmed, ")")
		}
		if strings.HasSuffix(trimmed, "]") && strings.Count(trimmed, "]") > strings.Count(trimmed, "[") {
			trimmed = strings.TrimSuffix(trimmed, "]")
		}
		if trimmed == link {
			return link
		}
		link = trimmed
	}
}
