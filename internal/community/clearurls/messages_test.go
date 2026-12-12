package clearurls

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

const testLink = "https://example.com/"

func TestIsLinkMessage(t *testing.T) {
	webhookID := snowflake.ID(1)
	for _, tc := range []struct {
		name    string
		message discord.Message
		want    bool
	}{
		{name: "link", message: discord.Message{Content: "see https://example.com/"}, want: true},
		{name: "no link", message: discord.Message{Content: "hello"}, want: false},
		{name: "bot author", message: discord.Message{Author: discord.User{Bot: true}, Content: testLink}, want: false},
		{name: "webhook", message: discord.Message{WebhookID: &webhookID, Content: testLink}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLinkMessage(tc.message); got != tc.want {
				t.Fatalf("isLinkMessage = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHandleMessageDropsWhenBusy(t *testing.T) {
	discardLogs(t)
	api := &deliveryREST{}
	event := deliveryEvent(&bot.Client{Rest: api})
	event.Message.Content = testLink
	cache := &catalogCache{providers: []provider{{}}, nextRefresh: time.Now().Add(time.Hour)}
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	dropped := new(atomic.Uint64)

	handleMessage(t.Context(), event, slots, cache, dropped)
	if api.message.Embeds != nil {
		t.Fatalf("busy handler still replied: %+v", api.message)
	}
	if dropped.Load() != 1 {
		t.Fatalf("dropped = %d, want 1", dropped.Load())
	}
	<-slots
}

func TestHandleMessageRepliesToLink(t *testing.T) {
	providers, err := readCatalog(strings.NewReader(exampleCatalog))
	if err != nil {
		t.Fatal(err)
	}
	cache := &catalogCache{providers: providers, nextRefresh: time.Now().Add(time.Hour)}
	api := &deliveryREST{sent: make(chan struct{}, 1)}
	event := deliveryEvent(&bot.Client{Rest: api})
	event.Message.Content = "https://shop.example/item?campaign=1"

	handleMessage(t.Context(), event, make(chan struct{}, 1), cache, nil)
	select {
	case <-api.sent:
	case <-time.After(2 * time.Second):
		t.Fatal("cleaned links were not delivered")
	}
	if len(api.message.Embeds) != 1 || !strings.Contains(api.message.Embeds[0].Description, "https://shop.example/item") {
		t.Fatalf("message = %+v", api.message)
	}
}
