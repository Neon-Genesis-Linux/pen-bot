package community

import (
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

const testBotMention = "<@900>"

type recordedReaction struct {
	channelID snowflake.ID
	messageID snowflake.ID
	emoji     string
}

type mentionTestREST struct {
	rest.Rest
	mu         sync.Mutex
	messages   []discord.MessageCreate
	reactions  []recordedReaction
	messageErr error
	started    chan struct{}
	release    chan struct{}
	finished   chan struct{}
}

func (r *mentionTestREST) CreateMessage(_ snowflake.ID, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	if r.started != nil {
		r.started <- struct{}{}
		<-r.release
	}
	r.mu.Lock()
	r.messages = append(r.messages, message)
	r.mu.Unlock()
	if r.finished != nil {
		r.finished <- struct{}{}
	}
	return nil, r.messageErr
}

func (r *mentionTestREST) AddReaction(channelID, messageID snowflake.ID, emoji string, _ ...rest.RequestOpt) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reactions = append(r.reactions, recordedReaction{channelID: channelID, messageID: messageID, emoji: emoji})
	return nil
}

func mentionEvent(client *bot.Client, content string) *events.GuildMessageCreate {
	return &events.GuildMessageCreate{GenericGuildMessage: &events.GenericGuildMessage{
		GenericEvent: events.NewGenericEvent(client, 0, 0),
		GuildID:      100,
		ChannelID:    101,
		Message:      discord.Message{ID: 500, Author: discord.User{ID: 200}, Content: content},
	}}
}

func TestBotMentionText(t *testing.T) {
	const botID snowflake.ID = 900
	webhookID := snowflake.ID(1)
	for _, tc := range []struct {
		name     string
		message  discord.Message
		botID    snowflake.ID
		wantText string
		want     bool
	}{
		{name: "mention", message: discord.Message{Content: testBotMention}, botID: botID, wantText: "", want: true},
		{name: "nickname mention", message: discord.Message{Content: " <@!900> hi"}, botID: botID, wantText: "hi", want: true},
		{name: "not leading", message: discord.Message{Content: "hi <@900>"}, botID: botID, want: false},
		{name: "other user", message: discord.Message{Content: "<@901>"}, botID: botID, want: false},
		{name: "no closing bracket", message: discord.Message{Content: "<@900"}, botID: botID, want: false},
		{name: "bot author", message: discord.Message{Author: discord.User{Bot: true}, Content: testBotMention}, botID: botID, want: false},
		{name: "webhook", message: discord.Message{WebhookID: &webhookID, Content: testBotMention}, botID: botID, want: false},
		{name: "unknown bot", message: discord.Message{Content: testBotMention}, botID: 0, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, ok := botMentionText(tc.message, tc.botID)
			if ok != tc.want || text != tc.wantText {
				t.Fatalf("botMentionText = %q, %v; want %q, %v", text, ok, tc.wantText, tc.want)
			}
		})
	}
}

func TestMentionCommandRegistry(t *testing.T) {
	registry := newMentionCommandRegistry()
	if registry.isCommand("s hello") {
		t.Fatal("empty registry treated a word as a command")
	}
	if !registry.register(" S ") {
		t.Fatal("single-word prefix was rejected")
	}
	if !registry.isCommand("s hello") || !registry.isCommand("S") {
		t.Fatal("registered prefix was not matched case-insensitively")
	}
	if registry.isCommand("show hello") {
		t.Fatal("unregistered prefix was treated as a command")
	}
	if registry.register(" ") || registry.isCommand("") {
		t.Fatal("blank prefix matched a bare mention")
	}
	if registry.register("two words") || registry.isCommand("two words") {
		t.Fatal("multi-word prefix was registered")
	}

	var group sync.WaitGroup
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			if !registry.register("race") {
				t.Error("concurrent registration was rejected")
			}
			if !registry.isCommand("race x") {
				t.Error("concurrent registration was not visible")
			}
		}()
	}
	group.Wait()
}

func TestMentionDispatcherDropsWhenBusy(t *testing.T) {
	discardLogs(t)
	api := &mentionTestREST{}
	client := &bot.Client{ApplicationID: 900, Rest: api}
	dispatcher := newMentionDispatcher(newMentionCommandRegistry())
	for range cap(dispatcher.slots) {
		dispatcher.slots <- struct{}{}
	}

	dispatcher.handle(t.Context(), mentionEvent(client, testBotMention))
	if len(api.messages) != 0 || len(api.reactions) != 0 {
		t.Fatalf("busy handler still replied: messages=%+v reactions=%+v", api.messages, api.reactions)
	}
	if dispatcher.dropped.Load() != 1 {
		t.Fatalf("dropped = %d, want 1", dispatcher.dropped.Load())
	}
	for range cap(dispatcher.slots) {
		<-dispatcher.slots
	}
}

func TestMentionGreetingHandlerSkipsRegisteredCommand(t *testing.T) {
	api := &mentionTestREST{}
	client := &bot.Client{ApplicationID: 900, Rest: api}
	registry := newMentionCommandRegistry()
	registry.register("s")
	handle := newMentionGreetingHandler(registry)

	handle(t.Context(), mentionEvent(client, testBotMention+" s hello"))
	if len(api.messages) != 0 || len(api.reactions) != 0 {
		t.Fatalf("command mention was greeted: messages=%+v reactions=%+v", api.messages, api.reactions)
	}
}

func TestGreetingGate(t *testing.T) {
	now := time.Unix(1000, 0)
	gate := &greetingGate{now: func() time.Time { return now }, cooldown: mentionCooldown}
	if !gate.claim() {
		t.Fatal("first ping should greet")
	}
	if gate.claim() {
		t.Fatal("second ping inside the window should not greet")
	}
	now = now.Add(mentionCooldown)
	if !gate.claim() {
		t.Fatal("ping at the window boundary should greet")
	}
}

func TestHandleMentionGreeting(t *testing.T) {
	now := time.Unix(1000, 0)
	gate := &greetingGate{now: func() time.Time { return now }, cooldown: mentionCooldown}
	api := &mentionTestREST{}
	event := mentionEvent(&bot.Client{Rest: api}, testBotMention)

	handleMentionGreeting(t.Context(), event, gate)
	if len(api.messages) != 1 || api.messages[0].Content != mentionGreeting {
		t.Fatalf("first ping messages = %+v", api.messages)
	}
	reference := api.messages[0].MessageReference
	if reference == nil || reference.MessageID == nil || *reference.MessageID != event.Message.ID {
		t.Fatalf("greeting did not reply to the ping: %+v", reference)
	}
	if len(api.reactions) != 0 {
		t.Fatalf("first ping reacted: %+v", api.reactions)
	}

	handleMentionGreeting(t.Context(), event, gate)
	if len(api.messages) != 1 || len(api.reactions) != 1 {
		t.Fatalf("second ping messages = %+v, reactions = %+v", api.messages, api.reactions)
	}
	if got := api.reactions[0]; got.emoji != mentionReaction || got.messageID != event.Message.ID || got.channelID != event.ChannelID {
		t.Fatalf("reaction = %+v", got)
	}

	now = now.Add(mentionCooldown)
	handleMentionGreeting(t.Context(), event, gate)
	if len(api.messages) != 2 {
		t.Fatalf("ping after the window messages = %+v", api.messages)
	}
}

func TestFailedGreetingKeepsCooldown(t *testing.T) {
	discardLogs(t)
	gate := &greetingGate{now: time.Now, cooldown: mentionCooldown}
	api := &mentionTestREST{messageErr: errors.New("send failed")}
	event := mentionEvent(&bot.Client{Rest: api}, testBotMention)

	handleMentionGreeting(t.Context(), event, gate)
	handleMentionGreeting(t.Context(), event, gate)
	if len(api.messages) != 1 || len(api.reactions) != 1 {
		t.Fatalf("messages = %+v, reactions = %+v", api.messages, api.reactions)
	}
}

func TestConcurrentMentionGreetingClaimsOnce(t *testing.T) {
	gate := &greetingGate{now: time.Now, cooldown: mentionCooldown}
	api := &mentionTestREST{}
	event := mentionEvent(&bot.Client{Rest: api}, testBotMention)

	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			handleMentionGreeting(t.Context(), event, gate)
		}()
	}
	group.Wait()
	if len(api.messages) != 1 || len(api.reactions) != 1 {
		t.Fatalf("messages = %+v, reactions = %+v", api.messages, api.reactions)
	}
}

func TestMentionGreetingHandlerDoesNotBlockDispatch(t *testing.T) {
	api := &mentionTestREST{
		started:  make(chan struct{}, 1),
		release:  make(chan struct{}),
		finished: make(chan struct{}, 1),
	}
	release := sync.OnceFunc(func() { close(api.release) })
	t.Cleanup(release)
	client := &bot.Client{ApplicationID: 900, Rest: api}
	handle := newMentionGreetingHandler(newMentionCommandRegistry())

	dispatched := make(chan struct{})
	go func() {
		handle(t.Context(), mentionEvent(client, testBotMention))
		close(dispatched)
	}()
	select {
	case <-api.started:
	case <-time.After(2 * time.Second):
		t.Fatal("mention did not reach the mock REST client")
	}
	select {
	case <-dispatched:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch waited for REST")
	}
	release()
	select {
	case <-api.finished:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not finish after release")
	}
}

func discardLogs(t *testing.T) {
	t.Helper()
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(previous) })
}
