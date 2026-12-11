package community

import (
	"errors"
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
}

func (r *mentionTestREST) CreateMessage(_ snowflake.ID, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	if r.started != nil {
		r.started <- struct{}{}
		<-r.release
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, message)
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

func TestIsBotMention(t *testing.T) {
	const botID snowflake.ID = 900
	webhookID := snowflake.ID(1)
	for _, tc := range []struct {
		name    string
		message discord.Message
		botID   snowflake.ID
		want    bool
	}{
		{name: "mention", message: discord.Message{Content: testBotMention}, botID: botID, want: true},
		{name: "nickname mention", message: discord.Message{Content: " <@!900> hi"}, botID: botID, want: true},
		{name: "not leading", message: discord.Message{Content: "hi <@900>"}, botID: botID, want: false},
		{name: "other user", message: discord.Message{Content: "<@901>"}, botID: botID, want: false},
		{name: "no closing bracket", message: discord.Message{Content: "<@900"}, botID: botID, want: false},
		{name: "bot author", message: discord.Message{Author: discord.User{Bot: true}, Content: testBotMention}, botID: botID, want: false},
		{name: "webhook", message: discord.Message{WebhookID: &webhookID, Content: testBotMention}, botID: botID, want: false},
		{name: "unknown bot", message: discord.Message{Content: testBotMention}, botID: 0, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isBotMention(tc.message, tc.botID); got != tc.want {
				t.Fatalf("isBotMention = %v, want %v", got, tc.want)
			}
		})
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

func TestMentionGreetingListenerDoesNotBlockDispatch(t *testing.T) {
	api := &mentionTestREST{started: make(chan struct{}, 1), release: make(chan struct{})}
	defer close(api.release)
	client := &bot.Client{ApplicationID: 900, Rest: api}
	listener := newMentionGreetingListener(t.Context())

	dispatched := make(chan struct{})
	go func() {
		listener.OnEvent(mentionEvent(client, testBotMention))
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
}
