package community

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

type blockedSnippetREST struct {
	rest.Rest
	started chan struct{}
	release chan struct{}
}

func (r *blockedSnippetREST) CreateMessage(_ snowflake.ID, _ discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	close(r.started)
	<-r.release
	return nil, context.Canceled
}

func TestSnippetMentionDoesNotBlockGatewayDispatch(t *testing.T) {
	api := &blockedSnippetREST{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(api.release) })
	client := &bot.Client{ApplicationID: 900, Rest: api}
	event := &events.GuildMessageCreate{GenericGuildMessage: &events.GenericGuildMessage{
		GenericEvent: events.NewGenericEvent(client, 0, 0), GuildID: 100, ChannelID: 101,
		Message: discord.Message{Author: discord.User{ID: 200}, Content: "<@900> s"},
	}}
	dispatched := make(chan struct{})
	listener := snippetMentionListener(t.Context())
	go func() {
		listener.OnEvent(event)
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

type snippetTestREST struct {
	rest.Rest
	update       discord.MessageUpdate
	guild        discord.RestGuild
	guildLookups int
	guildErr     error
	history      []discord.Message
	posts        []discord.MessageCreate
}

func (r *snippetTestREST) CreateMessage(_ snowflake.ID, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.posts = append(r.posts, message)
	return nil, nil
}

func (r *snippetTestREST) GetMessage(channelID, messageID snowflake.ID, _ ...rest.RequestOpt) (*discord.Message, error) {
	for _, message := range r.history {
		if message.ChannelID == channelID && message.ID == messageID {
			return &message, nil
		}
	}
	return nil, context.Canceled
}

func (r *snippetTestREST) GetMessages(channelID, _, before, _ snowflake.ID, limit int, _ ...rest.RequestOpt) ([]discord.Message, error) {
	messages := make([]discord.Message, 0, limit)
	for _, message := range r.history {
		if message.ChannelID == channelID && message.ID < before && len(messages) < limit {
			messages = append(messages, message)
		}
	}
	return messages, nil
}

func (r *snippetTestREST) GetGuild(_ snowflake.ID, _ bool, _ ...rest.RequestOpt) (*discord.RestGuild, error) {
	r.guildLookups++
	if r.guildErr != nil {
		return nil, r.guildErr
	}
	return &r.guild, nil
}

func (r *snippetTestREST) UpdateInteractionResponse(_ snowflake.ID, _ string, update discord.MessageUpdate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.update = update
	return nil, nil
}

func TestSnippetCommandWorkflow(t *testing.T) {
	database, err := db.New(db.Config{Path: filepath.Join(t.TempDir(), "snippets.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := db.ApplyMigrations(t.Context(), database); err != nil {
		t.Fatal(err)
	}
	previous := db.GlobalDB()
	db.SetGlobalDB(database)
	t.Cleanup(func() { db.SetGlobalDB(previous) })

	mux := handler.New()
	routeSnippetCommands(mux)
	mux.MessageCommand("/"+snippetMessageCommand, openSnippetMessageModal)
	mux.Modal(snippetImportModal+"{selected}", submitSnippetModal)
	mux.Error(func(_ *handler.InteractionEvent, err error) { t.Fatal(err) })
	api := &snippetTestREST{guild: discord.RestGuild{
		Guild: discord.Guild{ID: 100, OwnerID: 201},
		Roles: []discord.Role{{ID: 300, Permissions: discord.PermissionManageMessages}},
	}}
	cacheKey := snippetStaffCachePrefix + api.guild.ID.String()
	db.DeleteCacheEntry(cacheKey)
	t.Cleanup(func() { db.DeleteCacheEntry(cacheKey) })

	dispatch := func(interaction discord.Interaction, wantType discord.InteractionResponseType) discord.InteractionResponseData {
		t.Helper()
		var response discord.InteractionResponseData
		var responseType discord.InteractionResponseType
		mux.OnEvent(&events.InteractionCreate{
			GenericEvent: events.NewGenericEvent(&bot.Client{Rest: api}, 0, 0),
			Interaction:  interaction,
			Respond: func(gotType discord.InteractionResponseType, data discord.InteractionResponseData, _ ...rest.RequestOpt) error {
				responseType, response = gotType, data
				return nil
			},
		})
		if responseType != wantType {
			t.Fatalf("got response type %d, want %d", responseType, wantType)
		}
		return response
	}
	const owner = `{"user":{"id":"200"},"permissions":"3072"}`
	const guildStaff = `{"user":{"id":"202"},"roles":["300"],"permissions":"0"}`
	channelStaff := fmt.Sprintf(`{"user":{"id":"203"},"permissions":"%d"}`, uint64(discord.PermissionManageMessages))
	command := func(member, options string, wantType discord.InteractionResponseType) discord.MessageCreate {
		t.Helper()
		var interaction discord.ApplicationCommandInteraction
		name := snippetsCommand
		if strings.HasPrefix(options, `{"type":3`) {
			name = snippetCommand
		}
		input := `{"guild_id":"100","channel":{"id":"101","type":0,"guild_id":"100"},"app_permissions":"19456","member":` + member + `,` +
			`"data":{"type":1,"name":"` + name + `","options":[` + options + `]}}`
		if err := json.Unmarshal([]byte(input), &interaction); err != nil {
			t.Fatal(err)
		}
		response, ok := dispatch(interaction, wantType).(discord.MessageCreate)
		if !ok {
			t.Fatal("expected a message response")
		}
		return response
	}
	suggest := func(member, action, prefix string, want ...string) {
		t.Helper()
		var interaction discord.AutocompleteInteraction
		name := snippetCommand
		options := fmt.Sprintf(`{"type":3,"name":"name","value":%q,"focused":true}`, prefix)
		if action != "" {
			name = snippetsCommand
			options = fmt.Sprintf(`{"type":1,"name":%q,"options":[%s]}`, action, options)
		}
		input := fmt.Sprintf(`{"guild_id":"100","member":%s,"data":{"name":%q,"options":[%s]}}`, member, name, options)
		if err := json.Unmarshal([]byte(input), &interaction); err != nil {
			t.Fatal(err)
		}
		result, ok := dispatch(interaction, discord.InteractionResponseTypeAutocompleteResult).(discord.AutocompleteResult)
		if !ok {
			t.Fatal("expected autocomplete choices")
		}
		names := make([]string, 0, len(result.Choices))
		for _, choice := range result.Choices {
			names = append(names, choice.ChoiceName())
		}
		if !slices.Equal(names, want) {
			t.Fatalf("%s suggestions = %v, want %v", action, names, want)
		}
	}

	created := command(owner, `{"type":1,"name":"create","options":[
		{"type":3,"name":"name","value":" HELLO "},{"type":3,"name":"text","value":"  @everyone hello"}]}`,
		discord.InteractionResponseTypeDeferredCreateMessage)
	if !created.Flags.Has(discord.MessageFlagEphemeral) || api.update.Content == nil || *api.update.Content != "Created snippet `hello`." {
		t.Fatalf("unexpected create response: %+v, update: %+v", created, api.update)
	}

	suggest(owner, "", "HE", "hello")
	suggest(owner, snippetEdit, "", "hello")
	suggest(channelStaff, snippetDelete, "")
	suggest(channelStaff, snippetLock, "")
	suggest(guildStaff, snippetLock, "", "hello")
	if api.guildLookups != 1 {
		t.Fatalf("autocomplete made %d guild lookups, want 1", api.guildLookups)
	}
	db.DeleteCacheEntry(cacheKey)
	api.guildErr = context.DeadlineExceeded
	suggest(owner, snippetEdit, "", "hello")
	suggest(guildStaff, snippetLock, "")
	api.guildErr = nil
	suggest(guildStaff, snippetLock, "", "hello")

	const lock = `{"type":1,"name":"lock","options":[{"type":3,"name":"name","value":"hello"}]}`
	command(channelStaff, lock, discord.InteractionResponseTypeDeferredCreateMessage)
	if api.update.Content == nil || *api.update.Content != "You need server-wide Manage Messages permission to lock or unlock snippets." {
		t.Fatalf("unexpected channel-only lock response: %+v", api.update)
	}
	command(guildStaff, lock, discord.InteractionResponseTypeDeferredCreateMessage)
	if api.update.Content == nil || *api.update.Content != "Locked snippet `hello`." {
		t.Fatalf("unexpected guild staff lock response: %+v", api.update)
	}
	suggest(owner, snippetEdit, "")
	suggest(guildStaff, snippetEdit, "", "hello")
	suggest(guildStaff, snippetLock, "")
	suggest(guildStaff, snippetUnlock, "", "hello")

	const edit = `{"type":1,"name":"edit","options":[
		{"type":3,"name":"name","value":"hello"},{"type":3,"name":"text","value":"  @everyone revised"}]}`
	command(owner, edit, discord.InteractionResponseTypeDeferredCreateMessage)
	if api.update.Content == nil || *api.update.Content != "That snippet does not exist, or you cannot change it. Members can change only their own unlocked snippets." {
		t.Fatalf("unexpected locked owner edit response: %+v", api.update)
	}
	command(guildStaff, edit, discord.InteractionResponseTypeDeferredCreateMessage)
	if api.update.Content == nil || *api.update.Content != "Updated snippet `hello`." {
		t.Fatalf("unexpected guild staff edit response: %+v", api.update)
	}

	const revisedText = "  @everyone revised"
	preview := command(owner, `{"type":1,"name":"preview","options":[{"type":3,"name":"name","value":"hello"}]}`,
		discord.InteractionResponseTypeDeferredCreateMessage)
	if !preview.Flags.Has(discord.MessageFlagEphemeral) || api.update.Embeds == nil || len(*api.update.Embeds) != 1 ||
		(*api.update.Embeds)[0].Description != revisedText || (*api.update.Embeds)[0].Color != snippetOrange ||
		api.update.AllowedMentions == nil || api.update.AllowedMentions.Parse == nil || len(api.update.AllowedMentions.Parse) != 0 {
		t.Fatalf("unexpected preview response: %+v, update: %+v", preview, api.update)
	}

	const show = `{"type":3,"name":"name","value":"hello"}`
	blocked := command(channelStaff, show, discord.InteractionResponseTypeCreateMessage)
	if !blocked.Flags.Has(discord.MessageFlagEphemeral) || !strings.Contains(blocked.Content, "need permission to post") {
		t.Fatalf("posting without channel permission = %+v", blocked)
	}
	shown := command(owner, show, discord.InteractionResponseTypeCreateMessage)
	if shown.Flags.Has(discord.MessageFlagEphemeral) || len(shown.Embeds) != 1 || shown.Embeds[0].Description != revisedText ||
		shown.Embeds[0].Color != snippetBlue ||
		shown.AllowedMentions == nil || shown.AllowedMentions.Parse == nil || len(shown.AllowedMentions.Parse) != 0 {
		t.Fatalf("unexpected show response: %+v", shown)
	}
	repeated := command(owner, show, discord.InteractionResponseTypeCreateMessage)
	if !repeated.Flags.Has(discord.MessageFlagEphemeral) || repeated.Content != "That snippet was just posted. Wait 10 seconds between posts of the same snippet." {
		t.Fatalf("unexpected repeat response: %+v", repeated)
	}
	missing := command(owner, `{"type":3,"name":"name","value":"missing"}`,
		discord.InteractionResponseTypeCreateMessage)
	if !missing.Flags.Has(discord.MessageFlagEphemeral) || missing.Content != "That snippet does not exist in this server." {
		t.Fatalf("unexpected missing response: %+v", missing)
	}

	for i := range snippetPageSize + 1 {
		if err := db.CreateSnippet(t.Context(), database, "100", fmt.Sprintf("page_%02d", i), "200", "example"); err != nil {
			t.Fatal(err)
		}
	}
	list := command(owner, `{"type":1,"name":"list","options":[{"type":3,"name":"prefix","value":"PAGE_"}]}`,
		discord.InteractionResponseTypeDeferredCreateMessage)
	if !list.Flags.Has(discord.MessageFlagEphemeral) || api.update.Embeds == nil || len(*api.update.Embeds) != 1 ||
		strings.Count((*api.update.Embeds)[0].Description, "\n- ") != snippetPageSize ||
		strings.Contains((*api.update.Embeds)[0].Description, "`page_20`") {
		t.Fatalf("unexpected first list page: %+v", api.update.Embeds)
	}
	click := func(update discord.MessageUpdate, buttonIndex int) discord.MessageUpdate {
		t.Helper()
		if update.Components == nil || len(*update.Components) != 2 {
			t.Fatal("expected a select menu and a row of pagination buttons")
		}
		row, ok := (*update.Components)[1].(discord.ActionRowComponent)
		if !ok || len(row.Components) != 2 {
			t.Fatalf("invalid pagination row: %+v", row)
		}
		button, ok := row.Components[buttonIndex].(discord.ButtonComponent)
		if !ok || button.Disabled {
			t.Fatalf("invalid pagination button: %+v", button)
		}
		var interaction discord.ComponentInteraction
		input := fmt.Sprintf(`{"guild_id":"100","channel":{"id":"101","type":0},"member":%s,"data":{"component_type":2,"custom_id":%q}}`, owner, button.CustomID)
		if err := json.Unmarshal([]byte(input), &interaction); err != nil {
			t.Fatal(err)
		}
		page, ok := dispatch(interaction, discord.InteractionResponseTypeUpdateMessage).(discord.MessageUpdate)
		if !ok {
			t.Fatal("expected pagination to update the original message")
		}
		return page
	}
	lastPage := click(api.update, 1)
	if lastPage.Embeds == nil || len(*lastPage.Embeds) != 1 ||
		!strings.HasSuffix((*lastPage.Embeds)[0].Description, "\n- `page_20` — <@200>\n") ||
		strings.Count((*lastPage.Embeds)[0].Description, "\n- ") != 1 {
		t.Fatalf("unexpected last list page: %+v", lastPage.Embeds)
	}
	firstPage := click(lastPage, 0)
	if firstPage.Embeds == nil || len(*firstPage.Embeds) != 1 || (*firstPage.Embeds)[0].Description != (*api.update.Embeds)[0].Description {
		t.Fatalf("previous button did not return to the first filtered page: %+v", firstPage.Embeds)
	}

	t.Run("mention opens a private browser and sends a current preview", func(t *testing.T) {
		metadata := func(group, action, options string) {
			t.Helper()
			var interaction discord.ApplicationCommandInteraction
			input := fmt.Sprintf(`{"guild_id":"100","channel":{"id":"101","type":0},"member":%s,`+
				`"data":{"type":1,"name":"snippets","options":[{"type":2,"name":%q,"options":[{"type":1,"name":%q,"options":[%s]}]}]}}`,
				owner, group, action, options)
			if err := json.Unmarshal([]byte(input), &interaction); err != nil {
				t.Fatal(err)
			}
			dispatch(interaction, discord.InteractionResponseTypeDeferredCreateMessage)
		}
		const target = `{"type":3,"name":"name","value":"page_20"}`
		const tag = `{"type":3,"name":"tag","value":"guide"}`
		metadata("alias", "add", target+`,{"type":3,"name":"alias","value":"quick"}`)
		metadata("tag", "create", tag)
		metadata("tag", "attach", target+","+tag)
		suggest(owner, "", "qui", "quick → page_20")

		client := &bot.Client{ApplicationID: 900, Rest: api}
		message := &events.GuildMessageCreate{GenericGuildMessage: &events.GenericGuildMessage{
			GenericEvent: events.NewGenericEvent(client, 0, 0), GuildID: 100, ChannelID: 101,
			Message: discord.Message{Author: discord.User{ID: 200}, Content: "please <@900> s l"},
		}}
		dispatchMention := func() {
			if args, ok := parseSnippetMention(message.Message, client.ApplicationID); ok {
				handleSnippetMention(t.Context(), message, args)
			}
		}
		dispatchMention()
		if len(api.posts) != 0 {
			t.Fatal("a mention in ordinary conversation was treated as a command")
		}
		message.Message.Content = "<@900> s l qui tag:guide"
		dispatchMention()
		if len(api.posts) != 1 || len(api.posts[0].Embeds) != 0 || strings.Contains(api.posts[0].Content, "guide") {
			t.Fatalf("unexpected public launcher: %+v", api.posts)
		}
		buttonID := func(components []discord.LayoutComponent) string {
			t.Helper()
			return components[0].(discord.ActionRowComponent).Components[0].(discord.ButtonComponent).CustomID
		}
		control := func(user, data string, responseType discord.InteractionResponseType) discord.InteractionResponseData {
			t.Helper()
			var interaction discord.ComponentInteraction
			input := fmt.Sprintf(`{"guild_id":"100","channel":{"id":"101","type":0},"app_permissions":"19456",`+
				`"member":{"user":{"id":%q},"permissions":"3072"},"data":%s}`, user, data)
			if err := json.Unmarshal([]byte(input), &interaction); err != nil {
				t.Fatal(err)
			}
			return dispatch(interaction, responseType)
		}
		buttonData := func(id string) string { return fmt.Sprintf(`{"component_type":2,"custom_id":%q}`, id) }
		launcher := buttonData(buttonID(api.posts[0].Components))
		denied := control("201", launcher, discord.InteractionResponseTypeCreateMessage).(discord.MessageCreate)
		if !denied.Flags.Has(discord.MessageFlagEphemeral) {
			t.Fatal("launcher denial was not private")
		}
		opened := control("200", launcher, discord.InteractionResponseTypeDeferredCreateMessage).(discord.MessageCreate)
		if !opened.Flags.Has(discord.MessageFlagEphemeral) {
			t.Fatal("browser was not private")
		}
		menu := (*api.update.Components)[0].(discord.ActionRowComponent).Components[0].(discord.StringSelectMenuComponent)
		selectData := fmt.Sprintf(`{"component_type":3,"custom_id":%q,"values":[%q]}`, menu.CustomID, menu.Options[0].Value)
		preview := control("200", selectData, discord.InteractionResponseTypeUpdateMessage).(discord.MessageUpdate)
		if (*preview.Embeds)[0].Title != "page_20" || (*preview.Embeds)[0].Color != snippetOrange ||
			(*preview.Embeds)[0].Footer == nil || (*preview.Embeds)[0].Footer.Text != "Aliases: quick" {
			t.Fatalf("unexpected selection preview: %+v", preview.Embeds)
		}
		_, mustUpdate := db.EditSnippet(t.Context(), database, "100", "page_20", "200", false, "current text")
		if mustUpdate != nil {
			t.Fatal(mustUpdate)
		}
		refreshed := control("200", buttonData(buttonID(*preview.Components)), discord.InteractionResponseTypeUpdateMessage).(discord.MessageUpdate)
		if len(api.posts) != 1 || (*refreshed.Embeds)[0].Description != "current text" {
			t.Fatal("stale preview should refresh without posting")
		}
		control("200", buttonData(buttonID(*refreshed.Components)), discord.InteractionResponseTypeDeferredCreateMessage)
		if len(api.posts) != 2 || api.posts[1].Embeds[0].Color != snippetBlue || api.posts[1].Embeds[0].Description != "current text" {
			t.Fatalf("Send did not post the refreshed snippet: %+v", api.posts)
		}
		message.Message.Content = "<@900> s quick"
		dispatchMention()
		if len(api.posts) != 3 || !strings.Contains(api.posts[2].Content, "was just posted") {
			t.Fatalf("mention post did not share the Send cooldown: %+v", api.posts)
		}
	})

	const unlock = `{"type":1,"name":"unlock","options":[{"type":3,"name":"name","value":"hello"}]}`
	api.guild.Roles[0].Permissions = 0
	suggest(guildStaff, snippetUnlock, "", "hello")
	command(guildStaff, unlock, discord.InteractionResponseTypeDeferredCreateMessage)
	if api.update.Content == nil || *api.update.Content != "You need server-wide Manage Messages permission to lock or unlock snippets." {
		t.Fatalf("cached permissions should not authorize unlock: %+v", api.update)
	}
	api.guild.Roles[0].Permissions = discord.PermissionManageMessages
	command(guildStaff, unlock, discord.InteractionResponseTypeDeferredCreateMessage)
	if api.update.Content == nil || *api.update.Content != "Unlocked snippet `hello`." {
		t.Fatalf("unexpected unlock response: %+v", api.update)
	}

	const remove = `{"type":1,"name":"delete","options":[{"type":3,"name":"name","value":"hello"}]}`
	command(owner, remove, discord.InteractionResponseTypeDeferredCreateMessage)
	if api.update.Components == nil || len(*api.update.Components) != 1 {
		t.Fatal("expected a delete confirmation")
	}
	confirmation := (*api.update.Components)[0].(discord.ActionRowComponent).Components[0].(discord.ButtonComponent)
	var confirm discord.ComponentInteraction
	confirmInput := fmt.Sprintf(`{"guild_id":"100","channel":{"id":"101","type":0},"member":%s,"data":{"component_type":2,"custom_id":%q}}`, owner, confirmation.CustomID)
	if err := json.Unmarshal([]byte(confirmInput), &confirm); err != nil {
		t.Fatal(err)
	}
	cancelButton := (*api.update.Components)[0].(discord.ActionRowComponent).Components[1].(discord.ButtonComponent)
	var cancelDelete discord.ComponentInteraction
	if err := json.Unmarshal([]byte(strings.Replace(confirmInput, confirmation.CustomID, cancelButton.CustomID, 1)), &cancelDelete); err != nil {
		t.Fatal(err)
	}
	dispatch(cancelDelete, discord.InteractionResponseTypeUpdateMessage)
	deniedDelete := dispatch(confirm, discord.InteractionResponseTypeCreateMessage).(discord.MessageCreate)
	if !deniedDelete.Flags.Has(discord.MessageFlagEphemeral) {
		t.Fatal("a stale confirmation should be rejected privately")
	}
	if _, err := db.GetSnippet(t.Context(), database, "100", "hello"); err != nil {
		t.Fatalf("cancelled deletion changed the snippet: %v", err)
	}
	command(owner, remove, discord.InteractionResponseTypeDeferredCreateMessage)
	confirmation = (*api.update.Components)[0].(discord.ActionRowComponent).Components[0].(discord.ButtonComponent)
	confirmInput = fmt.Sprintf(`{"guild_id":"100","channel":{"id":"101","type":0},"member":%s,"data":{"component_type":2,"custom_id":%q}}`, owner, confirmation.CustomID)
	if err := json.Unmarshal([]byte(confirmInput), &confirm); err != nil {
		t.Fatal(err)
	}
	dispatch(confirm, discord.InteractionResponseTypeDeferredUpdateMessage)
	if api.update.Embeds == nil || (*api.update.Embeds)[0].Description != "Deleted snippet `hello` and freed its aliases." {
		t.Fatalf("unexpected delete response: %+v", api.update)
	}
	suggest(owner, "", "hello")

	t.Run("import from a forum post", func(t *testing.T) {
		api.history = make([]discord.Message, 0, 30)
		for id := 530; id >= 501; id-- {
			api.history = append(api.history, discord.Message{ID: snowflake.ID(id), ChannelID: 501, Content: fmt.Sprint(id)})
		}
		var expected []string
		for id := 501; id <= 530; id++ {
			expected = append(expected, fmt.Sprint(id))
		}
		want := strings.Join(expected, "\n\n")
		const source = `{"guild_id":"100","channel":{"id":"501","type":11,"guild_id":"100","parent_id":"101"},` +
			`"app_permissions":"66560","member":{"user":{"id":"200"},"permissions":"66560"},`
		var slash discord.ApplicationCommandInteraction
		if err := json.Unmarshal([]byte(source+`"data":{"type":1,"name":"snippets","options":[
			{"type":1,"name":"create","options":[{"type":3,"name":"name","value":"forum-range"},
			{"type":3,"name":"first_message","value":"https://discord.com/channels/100/501/501"},
			{"type":3,"name":"last_message","value":"530"}]}]}}`), &slash); err != nil {
			t.Fatal(err)
		}
		dispatch(slash, discord.InteractionResponseTypeDeferredCreateMessage)
		checkSaved := func(name string) {
			t.Helper()
			got, err := db.GetSnippet(t.Context(), database, "100", name)
			if err != nil || got.Content != want {
				t.Fatalf("saved %q = %q, %v; want %q", name, got.Content, err, want)
			}
		}
		checkSaved("forum-range")

		var wrongChannel discord.ApplicationCommandInteraction
		if err := json.Unmarshal([]byte(source+`"data":{"type":1,"name":"snippets","options":[
			{"type":1,"name":"create","options":[{"type":3,"name":"name","value":"wrong-channel"},
			{"type":3,"name":"first_message","value":"https://discord.com/channels/100/101/501"},
			{"type":3,"name":"last_message","value":"530"}]}]}}`), &wrongChannel); err != nil {
			t.Fatal(err)
		}
		dispatch(wrongChannel, discord.InteractionResponseTypeDeferredCreateMessage)
		if api.update.Content == nil || !strings.Contains(*api.update.Content, "from this channel or forum post") {
			t.Fatalf("unexpected cross-channel range response: %+v", api.update)
		}

		var createModal discord.ApplicationCommandInteraction
		if err := json.Unmarshal([]byte(source+`"data":{"type":1,"name":"snippets","options":[
			{"type":1,"name":"create","options":[{"type":3,"name":"name","value":"new"}]}]}}`), &createModal); err != nil {
			t.Fatal(err)
		}
		slashModal, ok := dispatch(createModal, discord.InteractionResponseTypeModal).(discord.ModalCreate)
		if !ok || slashModal.CustomID != snippetImportModal+"0" || len(slashModal.Components) != 4 {
			t.Fatalf("unexpected slash create modal: %+v", slashModal)
		}

		var messageCommand discord.ApplicationCommandInteraction
		if err := json.Unmarshal([]byte(source+`"data":{"type":3,"name":"Save as snippet","target_id":"530",
			"resolved":{"messages":{"530":{"id":"530","channel_id":"501","content":"530"}}}}}`), &messageCommand); err != nil {
			t.Fatal(err)
		}
		modal, ok := dispatch(messageCommand, discord.InteractionResponseTypeModal).(discord.ModalCreate)
		if !ok || modal.CustomID != snippetImportModal+"530" || len(modal.Components) != 4 {
			t.Fatalf("unexpected message import modal: %+v", modal)
		}
		var submit discord.ModalSubmitInteraction
		submitInput := source + `"data":{"custom_id":"/snippet-create/530","components":[
			{"type":18,"component":{"type":4,"custom_id":"name","value":"forum-modal"}},
			{"type":18,"component":{"type":4,"custom_id":"text","value":"last"}},
			{"type":18,"component":{"type":4,"custom_id":"first_message","value":"501"}}]}}`
		if err := json.Unmarshal([]byte(submitInput), &submit); err != nil {
			t.Fatal(err)
		}
		dispatch(submit, discord.InteractionResponseTypeDeferredCreateMessage)
		checkSaved("forum-modal")

		api.history[len(api.history)-1].Content = strings.Repeat("x", db.SnippetContentLimit)
		if err := json.Unmarshal([]byte(strings.Replace(submitInput, "forum-modal", "too-long", 1)), &submit); err != nil {
			t.Fatal(err)
		}
		dispatch(submit, discord.InteractionResponseTypeDeferredCreateMessage)
		if api.update.Content == nil || !strings.Contains(*api.update.Content, "exceeds 1000 characters") {
			t.Fatalf("unexpected overlong range response: %+v", api.update)
		}
		if _, err := db.GetSnippet(t.Context(), database, "100", "too-long"); !errors.Is(err, db.ErrSnippetNotFound) {
			t.Fatalf("overlong range should not be saved: %v", err)
		}
	})
}
