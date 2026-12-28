package clearurls

import (
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

const exampleLink = "https://example.com/"

type deliveryREST struct {
	rest.Rest
	message discord.MessageCreate
	sent    chan struct{}
}

func (r *deliveryREST) CreateMessage(_ snowflake.ID, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.message = message
	if r.sent != nil {
		r.sent <- struct{}{}
	}
	return nil, nil
}

func deliveryEvent(client *bot.Client) *events.GuildMessageCreate {
	return &events.GuildMessageCreate{GenericGuildMessage: &events.GenericGuildMessage{
		GenericEvent: events.NewGenericEvent(client, 0, 0),
		GuildID:      100,
		ChannelID:    101,
		MessageID:    500,
		Message:      discord.Message{ID: 500},
	}}
}

func TestSendCleanedMessageSuppressesMentions(t *testing.T) {
	api := &deliveryREST{}
	if err := sendCleanedMessage(t.Context(), deliveryEvent(&bot.Client{Rest: api}), []string{exampleLink}); err != nil {
		t.Fatal(err)
	}
	if api.message.AllowedMentions == nil || api.message.AllowedMentions.Parse == nil || len(api.message.AllowedMentions.Parse) != 0 {
		t.Fatalf("allowed mentions = %+v", api.message.AllowedMentions)
	}
	if api.message.MessageReference == nil || api.message.MessageReference.MessageID == nil || *api.message.MessageReference.MessageID != 500 {
		t.Fatalf("message reference = %+v", api.message.MessageReference)
	}
	if len(api.message.Embeds) != 1 || !strings.Contains(api.message.Embeds[0].Description, "<https://example.com/>") {
		t.Fatalf("embeds = %+v", api.message.Embeds)
	}
}

func TestSendCleanedMessageKeepsWholeLinks(t *testing.T) {
	api := &deliveryREST{}
	event := deliveryEvent(&bot.Client{Rest: api})
	long := exampleLink + strings.Repeat("🐟", 2048)
	if err := sendCleanedMessage(t.Context(), event, []string{long}); err != nil {
		t.Fatal(err)
	}
	if len(api.message.Embeds) != 0 {
		t.Fatal("sent an oversized first link")
	}
	if err := sendCleanedMessage(t.Context(), event, []string{exampleLink, long}); err != nil {
		t.Fatal(err)
	}
	if len(api.message.Embeds) != 1 || api.message.Embeds[0].Description != "<"+exampleLink+">\n…" {
		t.Fatal("expected only the complete first link and a truncation marker")
	}
}

func TestSendCleanedMessageCapsDescription(t *testing.T) {
	api := &deliveryREST{}
	links := make([]string, 100)
	for i := range links {
		links[i] = exampleLink + strings.Repeat("a", 100)
	}
	if err := sendCleanedMessage(t.Context(), deliveryEvent(&bot.Client{Rest: api}), links); err != nil {
		t.Fatal(err)
	}
	if len(api.message.Embeds) != 1 {
		t.Fatalf("embeds = %+v", api.message.Embeds)
	}
	if got := len(utf16.Encode([]rune(api.message.Embeds[0].Description))); got > 4096 {
		t.Fatalf("description is %d UTF-16 units, want at most 4096", got)
	}
	if !strings.HasSuffix(api.message.Embeds[0].Description, "…") {
		t.Fatal("truncated description has no marker")
	}
}
