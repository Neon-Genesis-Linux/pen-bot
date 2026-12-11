package clearurls

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
)

// clearURLsWorkers bounds concurrent link handlers; excess messages are
// skipped.
const clearURLsWorkers = 4

var (
	linkPattern = regexp.MustCompile("(?i)https?://[^\\s<>\x60|\"\\p{Z}]+")
	catalog     catalogCache
)

// Register wires ClearURLs into the process-wide command and listener
// registry. Call it before core.Start.
func Register() {
	core.RegisterIntents(
		gateway.IntentGuildMessages,
		gateway.IntentMessageContent,
	)
	core.RegisterEventListener(newMessageHandler(&catalog))
}

func newMessageHandler(cache *catalogCache) func(context.Context, *events.GuildMessageCreate) {
	slots := make(chan struct{}, clearURLsWorkers)
	var dropped atomic.Uint64
	return func(ctx context.Context, event *events.GuildMessageCreate) {
		handleMessage(ctx, event, slots, cache, &dropped)
	}
}

func handleMessage(ctx context.Context, event *events.GuildMessageCreate, slots chan struct{}, cache *catalogCache, dropped *atomic.Uint64) {
	if ctx.Err() != nil || !isLinkMessage(event.Message) {
		return
	}
	// Disgo calls listeners synchronously. Bound the work without holding up
	// other events while the catalog or Discord REST is busy.
	select {
	case slots <- struct{}{}:
		if !core.RunBackground(func() {
			defer func() { <-slots }()
			processMessage(ctx, event, cache)
		}) {
			<-slots
		}
	default:
		if dropped != nil {
			count := dropped.Add(1)
			if count == 1 || count%100 == 0 {
				slog.Warn("cleaned URL reply skipped: all handlers busy", "dropped", count)
			}
		}
	}
}

func isLinkMessage(message discord.Message) bool {
	return !message.Author.Bot && message.WebhookID == nil && linkPattern.MatchString(message.Content)
}

func processMessage(ctx context.Context, event *events.GuildMessageCreate, cache *catalogCache) {
	providers := cache.get(ctx)
	if len(providers) == 0 || ctx.Err() != nil {
		return
	}

	links := cleanedLinks(providers, event.Message.Content)
	if len(links) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := sendCleanedMessage(ctx, event, links); err != nil {
		slog.Warn("could not deliver cleaned URLs", "channel_id", event.ChannelID, "message_id", event.MessageID, "error", err)
	}
}

// cleanedLinks returns each changed link in content once, in the order it
// first appears.
func cleanedLinks(providers []provider, content string) []string {
	var links []string
	seen := make(map[string]bool)
	for _, match := range linkPattern.FindAllString(content, -1) {
		link := trimLink(match)
		replacement := cleanURL(providers, link)
		if replacement != link && !seen[replacement] {
			seen[replacement] = true
			links = append(links, replacement)
		}
	}
	return links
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
