package community

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	// mentionCooldown is the window between greetings.
	mentionCooldown = 10 * time.Minute
	// mentionWorkers bounds concurrent mention handlers; excess mentions are
	// skipped.
	mentionWorkers = 4
)

// greetingGate allows one mention greeting per cooldown for the mentions
// handled by one listener. Register creates one listener, so this is
// effectively bot-wide. It is in memory, so a restart resets the window and
// separate instances do not share it.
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

// mentionCommandRegistry records the first words owned by other mention
// commands, so the greeting listener leaves those messages alone.
type mentionCommandRegistry struct {
	mu       sync.RWMutex
	prefixes map[string]struct{}
}

func newMentionCommandRegistry() *mentionCommandRegistry {
	return &mentionCommandRegistry{
		mu:       sync.RWMutex{},
		prefixes: make(map[string]struct{}),
	}
}

// register adds prefix as a first word. It reports false when prefix is not
// exactly one word, which would never match a command.
func (r *mentionCommandRegistry) register(prefix string) bool {
	fields := strings.Fields(prefix)
	if len(fields) != 1 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prefixes[strings.ToLower(fields[0])] = struct{}{}
	return true
}

func (r *mentionCommandRegistry) isCommand(rest string) bool {
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.prefixes[strings.ToLower(fields[0])]
	return ok
}

// mentionCommands is the process-wide registry. Other mention commands
// register their first word here during Register.
var mentionCommands = newMentionCommandRegistry()

// registerMentionOnce keeps a repeated Register from adding a second listener,
// which would have its own greeting window.
var registerMentionOnce sync.Once

func registerMentionGreeting() {
	registerMentionOnce.Do(func() {
		// Discord includes content for messages that mention the app, so the
		// privileged Message Content Intent is not needed here. Guild Messages
		// still gates the MESSAGE_CREATE event.
		core.RegisterIntents(gateway.IntentGuildMessages)
		core.RegisterEventListener(newMentionGreetingHandler(mentionCommands))
	})
}

// mentionDispatcher owns one listener's worker slots, greeting window and drop
// counter.
type mentionDispatcher struct {
	slots    chan struct{}
	gate     *greetingGate
	commands *mentionCommandRegistry
	dropped  atomic.Uint64
}

func newMentionDispatcher(commands *mentionCommandRegistry) *mentionDispatcher {
	return &mentionDispatcher{
		slots:    make(chan struct{}, mentionWorkers),
		gate:     newGreetingGate(),
		commands: commands,
		dropped:  atomic.Uint64{},
	}
}

// newMentionGreetingHandler returns a handler that leaves registered mention
// commands alone.
func newMentionGreetingHandler(commands *mentionCommandRegistry) func(context.Context, *events.GuildMessageCreate) {
	return newMentionDispatcher(commands).handle
}

func (d *mentionDispatcher) handle(ctx context.Context, e *events.GuildMessageCreate) {
	if e.GuildID == 0 || ctx.Err() != nil {
		return
	}
	rest, mentioned := botMentionText(e.Message, e.Client().ApplicationID)
	if !mentioned || d.commands.isCommand(rest) {
		return
	}
	// Disgo calls listeners synchronously. Bound the work without holding up
	// other events while Discord REST is busy.
	select {
	case d.slots <- struct{}{}:
		if !core.RunBackground(func() {
			defer func() { <-d.slots }()
			handleMentionGreeting(ctx, e, d.gate)
		}) {
			<-d.slots
		}
	default:
		count := d.dropped.Add(1)
		if count == 1 || count%100 == 0 {
			slog.Warn("mention greeting skipped: all handlers busy", "dropped", count)
		}
	}
}

// botMentionText reports whether the message starts with a mention of botID,
// and returns the trimmed text after it. Requiring the mention first keeps
// ordinary conversation about the bot from triggering a greeting.
func botMentionText(message discord.Message, botID snowflake.ID) (string, bool) {
	if message.Author.Bot || message.WebhookID != nil || botID == 0 {
		return "", false
	}
	mention, rest, ok := strings.Cut(strings.TrimSpace(message.Content), ">")
	id := botID.String()
	if !ok || (mention != "<@"+id && mention != "<@!"+id) {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

func handleMentionGreeting(ctx context.Context, e *events.GuildMessageCreate, gate *greetingGate) {
	if !gate.claim() {
		reactToMention(ctx, e)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := replyToMention(ctx, e); err != nil {
		slog.Warn("could not greet mention", "error", err)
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
			// Unlike the ClearURLs reply, a greeting is still useful if the
			// source message was deleted before delivery.
			FailIfNotExists: false,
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
