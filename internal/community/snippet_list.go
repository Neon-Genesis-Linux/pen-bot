package community

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

const (
	snippetUIRoute = "/snippet-ui/"
	snippetUITTL   = 10 * time.Minute
)

type snippetUI struct {
	Guild, Channel, User snowflake.ID
	Prefix, Tag          string
	After, Before        string
	First, Last          string
	Choices              []int64
	ID, Revision         int64
	TagAssignmentCount   int64
	Action, Name, Value  string
}

func newSnippetUI(i discord.Interaction) snippetUI {
	var state snippetUI
	state.Guild = *i.GuildID()
	state.User = i.Member().User.ID
	state.Channel = i.Channel().ID()
	return state
}

func (ui snippetUI) store() (string, error) {
	token := rand.Text()
	raw, err := json.Marshal(ui)
	if err != nil {
		return "", err
	}
	db.SetCacheEntry(snippetUIRoute+token, raw, snippetUITTL)
	return snippetUIRoute + token + "/", nil
}

func loadSnippetUI(token string, i discord.Interaction) (snippetUI, string) {
	var ui snippetUI
	if i.GuildID() == nil || i.Member() == nil || i.Channel().MessageChannel == nil {
		return ui, "Snippets are only available in a server channel."
	}
	raw, ok := db.GetCacheEntry(snippetUIRoute + token)
	if !ok || json.Unmarshal(raw, &ui) != nil || ui.Guild != *i.GuildID() || ui.Channel != i.Channel().ID() {
		return ui, "This snippet control has expired. Run the command again to reopen it."
	}
	if ui.User != i.Member().User.ID {
		return ui, "Only the person who requested this control can use it."
	}
	return ui, ""
}

func handleSnippetList(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if e.GuildID() == nil || e.Member() == nil || e.Channel().MessageChannel == nil {
		return core.ReplyError(e, "Snippets are only available in a server channel.")
	}
	database := db.GlobalDB()
	if database == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	ui := newSnippetUI(e.ApplicationCommandInteraction)
	ui.Prefix = normalizeSnippetName(data.String(snippetPrefix))
	ui.Tag = normalizeSnippetName(data.String(snippetTagOption))
	if (ui.Prefix != "" && !validSnippetName(ui.Prefix)) || (ui.Tag != "" && !validSnippetName(ui.Tag)) {
		return core.ReplyError(e, "Use letters, digits, hyphens or underscores for the prefix and tag.")
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.Ctx, 5*time.Second)
	defer cancel()
	update, err := snippetPage(ctx, database, ui)
	if err != nil {
		return core.EditError(e, snippetErrorMessage(err))
	}
	_, err = e.UpdateInteractionResponse(update)
	return err
}

func handleSnippetUIButton(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	ui, failure := loadSnippetUI(e.Vars["token"], e.ComponentInteraction)
	if failure != "" {
		return core.ReplyError(e, failure)
	}
	database := db.GlobalDB()
	if database == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	ctx, cancel := context.WithTimeout(e.Ctx, 2*time.Second)
	defer cancel()
	action := e.Vars["action"]
	switch action {
	case "open":
		return openMentionSnippetControl(ctx, database, ui, e)
	case "send":
		return sendSnippetPreview(ctx, database, ui, e)
	case "confirm", "cancel":
		// Ownership is checked above. Confirm and Cancel compete for one token.
		if (ui.Action != snippetDelete && ui.Action != snippetTagDelete) || ui.ID == 0 ||
			!db.TakeCacheEntry(snippetUIRoute+e.Vars["token"]) {
			return core.ReplyError(e, "This confirmation has already been used or expired. Run the delete command again.")
		}
		if action == "confirm" {
			return confirmSnippetAction(database, ui, e)
		}
		return e.UpdateMessage(snippetEmbedUpdate("", snippetNotice("Deletion cancelled.", snippetOrange), nil))
	case "next":
		ui.After, ui.Before = ui.Last, ""
	case "previous":
		ui.After, ui.Before = "", ui.First
	case "back":
	default:
		return core.ReplyError(e, "This snippet control is not supported.")
	}
	if ui.Action != snippetList {
		return core.ReplyError(e, "Open the snippet list before changing pages.")
	}
	update, err := snippetPage(ctx, database, ui)
	if err != nil {
		return core.ReplyError(e, snippetErrorMessage(err))
	}
	return e.UpdateMessage(update)
}

func handleSnippetUISelect(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
	ui, failure := loadSnippetUI(e.Vars["token"], e.ComponentInteraction)
	if failure != "" {
		return core.ReplyError(e, failure)
	}
	if ui.Action != snippetList || ui.ID != 0 {
		return core.ReplyError(e, "Open the snippet list before choosing a snippet.")
	}
	selection, ok := data.(discord.StringSelectMenuInteractionData)
	if !ok || len(selection.Values) != 1 {
		return core.ReplyError(e, "Choose one snippet to preview.")
	}
	id, err := strconv.ParseInt(selection.Values[0], 10, 64)
	if err != nil || !slices.Contains(ui.Choices, id) {
		return core.ReplyError(e, "That snippet is not on this page.")
	}
	database := db.GlobalDB()
	if database == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	ctx, cancel := context.WithTimeout(e.Ctx, 2*time.Second)
	defer cancel()
	snippet, err := db.GetSnippetByID(ctx, database, ui.Guild.String(), id)
	if err != nil {
		return core.ReplyError(e, snippetErrorMessage(err))
	}
	ui.Action = snippetList
	update, err := snippetPreviewUpdate(ui, snippet, "")
	if err != nil {
		return err
	}
	return e.UpdateMessage(update)
}

func snippetPage(ctx context.Context, database *db.DB, ui snippetUI) (discord.MessageUpdate, error) {
	ui.Action, ui.ID, ui.Revision = snippetList, 0, 0
	filter := db.SnippetFilter{Prefix: ui.Prefix, After: ui.After, Before: ui.Before, OwnerID: "", Locked: nil, Tag: ui.Tag}
	entries, err := db.ListSnippets(ctx, database, ui.Guild.String(), filter, snippetPageSize+1)
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	if len(entries) == 0 && (ui.After != "" || ui.Before != "") {
		ui.After, ui.Before = "", ""
		return snippetPage(ctx, database, ui)
	}
	more := len(entries) > snippetPageSize
	entries = entries[:min(len(entries), snippetPageSize)]
	previous, next := ui.After != "", more
	if ui.Before != "" {
		slices.Reverse(entries)
		previous, next = more, true
	}
	var description strings.Builder
	components := []discord.LayoutComponent{}
	if len(entries) == 0 {
		description.WriteString("No matching snippets.")
	} else {
		description.WriteString("Choose a snippet to preview, or use `/snippet` to post one.\n")
		if ui.Prefix != "" {
			fmt.Fprintf(&description, "Prefix: `%s`\n", ui.Prefix)
		}
		if ui.Tag != "" {
			fmt.Fprintf(&description, "Tag: `%s`\n", ui.Tag)
		}
		choices := make([]discord.StringSelectMenuOption, 0, len(entries))
		ui.Choices = make([]int64, 0, len(entries))
		for _, snippet := range entries {
			choices = append(choices, discord.NewStringSelectMenuOption(snippet.Name, strconv.FormatInt(snippet.ID, 10)))
			ui.Choices = append(ui.Choices, snippet.ID)
			fmt.Fprintf(&description, "- `%s` — <@%s>", snippet.Name, snippet.OwnerID)
			if snippet.MatchingAlias != "" {
				fmt.Fprintf(&description, " (alias `%s`)", snippet.MatchingAlias)
			}
			if snippet.Locked {
				description.WriteString(" (locked)")
			}
			description.WriteByte('\n')
		}
		ui.First, ui.Last = entries[0].Name, entries[len(entries)-1].Name
		path, err := ui.store()
		if err != nil {
			return discord.MessageUpdate{}, err
		}
		components = append(components, discord.NewActionRow(discord.NewStringSelectMenu(path+"select", "Preview a snippet", choices...)))
		if previous || next {
			components = append(components, discord.NewActionRow(
				discord.NewSecondaryButton("Previous", path+"previous").WithDisabled(!previous),
				discord.NewSecondaryButton("Next", path+"next").WithDisabled(!next),
			))
		}
	}
	embed := snippetNotice(description.String(), snippetOrange).WithTitle("Server snippets")
	return snippetEmbedUpdate("", embed, components), nil
}

func snippetPreviewUpdate(ui snippetUI, snippet db.Snippet, notice string) (discord.MessageUpdate, error) {
	ui.ID, ui.Revision = snippet.ID, snippet.Revision
	path, err := ui.store()
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	buttons := []discord.InteractiveComponent{discord.NewPrimaryButton("Send", path+"send")}
	if ui.Action == snippetList {
		buttons = append(buttons, discord.NewSecondaryButton("Back to results", path+"back"))
	}
	return snippetEmbedUpdate(notice, snippetEmbed(snippet, snippetOrange), []discord.LayoutComponent{discord.NewActionRow(buttons...)}), nil
}

func sendSnippetPreview(ctx context.Context, database *db.DB, ui snippetUI, e *handler.ComponentEvent) error {
	if ui.ID == 0 || ui.Revision == 0 {
		return core.ReplyError(e, "Open a snippet preview before sending.")
	}
	if failure := snippetPostingFailure(e.Client().Caches, e.ComponentInteraction); failure != "" {
		return core.ReplyError(e, failure)
	}
	// Acknowledge before claiming: the cooldown must not be consumed if the
	// interaction cannot be answered in time.
	if err := e.DeferUpdateMessage(); err != nil {
		return err
	}
	snippet, err := db.ClaimSnippetByID(ctx, database, ui.Guild.String(), ui.ID, ui.Revision)
	if errors.Is(err, db.ErrSnippetChanged) {
		update, updateErr := snippetPreviewUpdate(ui, snippet, "This snippet changed. Review it and press Send again.")
		if updateErr != nil {
			return updateErr
		}
		_, updateErr = e.UpdateInteractionResponse(update)
		return updateErr
	}
	if errors.Is(err, db.ErrSnippetNotFound) {
		components := []discord.LayoutComponent{}
		if ui.Action == snippetList {
			path, pathErr := ui.store()
			if pathErr != nil {
				return pathErr
			}
			components = append(components, discord.NewActionRow(discord.NewSecondaryButton("Back to results", path+"back")))
		}
		_, updateErr := e.UpdateInteractionResponse(snippetEmbedUpdate("", snippetNotice("This snippet was deleted.", snippetOrange), components))
		return updateErr
	}
	if err != nil {
		return core.EditError(e, snippetErrorMessage(err))
	}
	postCtx, cancel := context.WithTimeout(e.Ctx, 5*time.Second)
	defer cancel()
	if _, err := e.Client().Rest.CreateMessage(ui.Channel, snippetPostMessage(snippet), rest.WithCtx(postCtx)); err != nil {
		return core.EditError(e, "Couldn't post the snippet here. The short cooldown still applies.")
	}
	return updateSnippetResponse(e, "Snippet posted.")
}

func snippetPostingFailure(caches cache.Caches, i discord.Interaction) string {
	channel, member, app := i.Channel(), i.Member(), i.AppPermissions()
	locked := threadLocked(caches, channel.ID())
	if channel.MessageChannel == nil || member == nil || !canPostSnippet(channel.Type(), member.Permissions, locked) {
		return "You need permission to post in this channel or thread."
	}
	if app == nil || !canPostSnippet(channel.Type(), *app, locked, discord.PermissionEmbedLinks) {
		return "The bot needs permission to post here and Embed Links to send snippets."
	}
	return ""
}

// threadLocked reports whether the cached thread is locked. Discord rejects
// messages in a locked thread from anyone without Manage Threads.
func threadLocked(caches cache.Caches, channelID snowflake.ID) bool {
	if caches == nil {
		return false
	}
	thread, ok := caches.GuildThread(channelID)
	return ok && thread.ThreadMetadata.Locked
}

func canPostSnippet(channel discord.ChannelType, permissions discord.Permissions, locked bool, extra ...discord.Permissions) bool {
	if permissions.Has(discord.PermissionAdministrator) {
		return true
	}
	if locked && !permissions.Has(discord.PermissionManageThreads) {
		return false
	}
	send := discord.PermissionSendMessages
	switch channel {
	case discord.ChannelTypeGuildNewsThread, discord.ChannelTypeGuildPublicThread, discord.ChannelTypeGuildPrivateThread:
		send = discord.PermissionSendMessagesInThreads
	}
	return permissions.Has(discord.PermissionViewChannel, send) && permissions.Has(extra...)
}
