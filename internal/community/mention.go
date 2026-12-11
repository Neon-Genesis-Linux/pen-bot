package community

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
)

const (
	mentionGreeting = "Hi, I'm Pen Pen, and I like eating fish!"
	mentionReaction = "🐟"
	mentionCooldown = 10 * time.Minute
	mentionWorkers  = 4
)

// greetingGate allows one mention greeting per cooldown for the whole bot. It
// is in memory, so a restart resets the window and separate instances do not
// share it.
type greetingGate struct {
	mu       sync.Mutex
	now      func() time.Time
	cooldown time.Duration
	last     time.Time
}

func newGreetingGate() *greetingGate {
	return &greetingGate{
		mu:       sync.Mutex{},
		now:      time.Now,
		cooldown: mentionCooldown,
		last:     time.Time{},
	}
}

// claim reports whether a greeting may be sent now, and records it if so.
// Claiming before the REST call keeps an ambiguous send failure from allowing
// a second greeting inside the same window.
func (g *greetingGate) claim() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if !g.last.IsZero() && now.Before(g.last.Add(g.cooldown)) {
		return false
	}
	g.last = now
	return true
}

func registerMentionGreeting() {
	core.RegisterIntents(gateway.IntentGuildMessages, gateway.IntentMessageContent)
	core.RegisterEventListener(newMentionGreetingListener)
}

func newMentionGreetingListener(ctx context.Context) bot.EventListener {
	slots := make(chan struct{}, mentionWorkers)
	gate := newGreetingGate()
	return bot.NewListenerFunc(func(e *events.GuildMessageCreate) {
		if e.GuildID == 0 || ctx.Err() != nil || !isBotMention(e.Message, e.Client().ApplicationID) {
			return
		}
		// Disgo calls listeners synchronously. Bound the work without holding
		// up other events while Discord REST is busy.
		select {
		case slots <- struct{}{}:
			if !core.RunBackground(func() {
				defer func() { <-slots }()
				handleMentionGreeting(ctx, e, gate)
			}) {
				<-slots
			}
		default:
			slog.Debug("mention greeting skipped: all handlers busy")
		}
	})
}

// isBotMention reports whether the message starts with a mention of botID.
// Requiring the mention first keeps ordinary conversation about the bot from
// triggering a greeting.
func isBotMention(message discord.Message, botID snowflake.ID) bool {
	if message.Author.Bot || message.WebhookID != nil || botID == 0 {
		return false
	}
	mention, _, ok := strings.Cut(strings.TrimSpace(message.Content), ">")
	if !ok {
		return false
	}
	id := botID.String()
	return mention == "<@"+id || mention == "<@!"+id
}

func handleMentionGreeting(ctx context.Context, e *events.GuildMessageCreate, gate *greetingGate) {
	if !gate.claim() {
		reactToMention(ctx, e)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := replyToMention(ctx, e); err != nil {
		slog.Debug("could not greet mention", "error", err)
	}
}

func replyToMention(ctx context.Context, e *events.GuildMessageCreate) error {
	messageID, channelID, guildID := e.Message.ID, e.ChannelID, e.GuildID
	_, err := e.Client().Rest.CreateMessage(channelID, discord.MessageCreate{
		Content: mentionGreeting,
		AllowedMentions: &discord.AllowedMentions{
			Parse:       []discord.AllowedMentionType{},
			RepliedUser: false,
		},
		MessageReference: &discord.MessageReference{
			MessageID: &messageID,
			ChannelID: &channelID,
			GuildID:   &guildID,
		},
	}, rest.WithCtx(ctx))
	return err
}

func reactToMention(ctx context.Context, e *events.GuildMessageCreate) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := e.Client().Rest.AddReaction(e.ChannelID, e.Message.ID, mentionReaction, rest.WithCtx(ctx)); err != nil {
		slog.Debug("could not react to mention", "error", err)
	}
}
