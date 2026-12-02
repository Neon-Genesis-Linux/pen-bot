package community

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

const snippetMentionHelp = "Use `@bot s <name>` to post (or `s show <name>` for a name that matches a shortcut), `s l [prefix] [tag:tag-name]` to browse, `s p <name>` to preview, or `s c`, `s e`, `s d`, `s lo`, `s u`, `s a`, `s t` to manage snippets. Slash commands: `/snippet` and `/snippets`."

var snippetShortcuts = map[string]string{
	"l": snippetList, "p": snippetPreview, "c": snippetCreate, "e": snippetEdit,
	"d": snippetDelete, "lo": snippetLock, "u": snippetUnlock,
}

func registerSnippetMentions() {
	core.RegisterIntents(gateway.IntentGuildMessages, gateway.IntentGuilds)
	core.RegisterEventListener(snippetMentionListener)
}

func snippetMentionListener(ctx context.Context) bot.EventListener {
	slots := make(chan struct{}, 4)
	return bot.NewListenerFunc(func(e *events.GuildMessageCreate) {
		args, ok := parseSnippetMention(e.Message, e.Client().ApplicationID)
		if !ok || e.GuildID == 0 || ctx.Err() != nil {
			return
		}
		// Disgo calls listeners synchronously. Bound work without holding up
		// other interactions while SQLite or Discord REST is busy.
		select {
		case slots <- struct{}{}:
			if !core.RunBackground(func() {
				defer func() { <-slots }()
				defer func() {
					if recovered := recover(); recovered != nil {
						slog.Error("snippet mention handler panicked", "error", recovered)
					}
				}()
				handleSnippetMention(ctx, e, args)
			}) {
				<-slots
			}
		default:
			slog.Debug("snippet mention skipped: all handlers busy")
		}
	})
}

func parseSnippetMention(message discord.Message, botID snowflake.ID) ([]string, bool) {
	if message.Author.Bot || message.WebhookID != nil || botID == 0 {
		return nil, false
	}
	content := strings.TrimSpace(message.Content)
	mention, rest, ok := strings.Cut(content, ">")
	id := botID.String()
	if !ok || (mention != "<@"+id && mention != "<@!"+id) ||
		rest == "" || strings.TrimLeftFunc(rest, unicode.IsSpace) == rest {
		return nil, false
	}
	words := strings.Fields(rest)
	if len(words) == 0 || !strings.EqualFold(words[0], "s") {
		return nil, false
	}
	return words[1:], true
}

func handleSnippetMention(ctx context.Context, e *events.GuildMessageCreate, args []string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := respondSnippetMention(ctx, e, args); err != nil {
		slog.Debug("snippet mention response failed", "error", err)
	}
}

func respondSnippetMention(ctx context.Context, e *events.GuildMessageCreate, args []string) error {
	reply := func(message discord.MessageCreate) error {
		message.AllowedMentions = &snippetNoMentions
		_, err := e.Client().Rest.CreateMessage(e.ChannelID, message, rest.WithCtx(ctx))
		return err
	}
	if len(args) == 0 {
		return reply(discord.MessageCreate{Content: snippetMentionHelp})
	}
	database := db.GlobalDB()
	if database == nil {
		return reply(discord.MessageCreate{Content: snippetUnavailable})
	}

	var ui snippetUI
	ui.Guild, ui.Channel, ui.User = e.GuildID, e.ChannelID, e.Message.Author.ID
	key := strings.ToLower(args[0])
	ui.Action = snippetShortcuts[key]
	if key == "a" || key == "t" {
		if !parseSnippetMetadataMention(&ui, key, args[1:]) {
			return reply(discord.MessageCreate{Content: "Alias actions: `s a add <snippet> <alias>`, `s a remove <snippet> <alias>`. Tag actions: `s t create <tag>`, `s t attach <snippet> <tag>`, `s t detach <snippet> <tag>`, `s t delete <tag>`."})
		}
	} else if ui.Action != "" {
		if !parseSnippetManagementMention(&ui, args[1:]) {
			return reply(discord.MessageCreate{Content: snippetMentionHelp})
		}
	} else {
		if key == "show" {
			args = args[1:]
		}
		if len(args) != 1 || !validSnippetName(normalizeSnippetName(args[0])) {
			return reply(discord.MessageCreate{Content: snippetMentionHelp})
		}
		if failure := mentionPostingFailure(e); failure != "" {
			return reply(discord.MessageCreate{Content: failure})
		}
		snippet, err := db.ClaimSnippetByName(ctx, database, e.GuildID.String(), normalizeSnippetName(args[0]))
		if err != nil {
			return reply(discord.MessageCreate{Content: snippetErrorMessage(err)})
		}
		return reply(snippetPostMessage(snippet))
	}

	path, err := ui.store()
	if err != nil {
		return err
	}
	label := "Continue privately"
	if ui.Action == snippetList {
		label = "Open snippets"
	}
	return reply(discord.MessageCreate{
		Content: "Requested by <@" + ui.User.String() + ">.",
		Components: []discord.LayoutComponent{
			discord.NewActionRow(discord.NewSecondaryButton(label, path+"open")),
		},
	})
}

func mentionPostingFailure(e *events.GuildMessageCreate) string {
	client := e.Client()
	if client.Caches == nil {
		return ""
	}
	channel, ok := client.Caches.GuildMessageChannel(e.ChannelID)
	if !ok {
		return ""
	}
	var permissionChannel discord.GuildChannel = channel
	locked := false
	if thread, ok := channel.(discord.GuildThread); ok {
		locked = thread.ThreadMetadata.Locked
		parent := thread.ParentID()
		if parent == nil {
			return ""
		}
		// Forum and media parents supply overwrites but cannot receive messages.
		permissionChannel, ok = client.Caches.Channel(*parent)
		if !ok {
			return ""
		}
	}
	// The incoming message demonstrates the member could post here. REST
	// enforces the bot's final permissions if the gateway cache is incomplete.
	if _, guildKnown := client.Caches.Guild(e.GuildID); !guildKnown {
		return ""
	}
	if member, ok := client.Caches.SelfMember(e.GuildID); ok {
		permissions := client.Caches.MemberPermissionsInChannel(permissionChannel, member)
		// Receiving this message proves the bot can view the channel. Thread
		// membership can grant more than the parent overwrites say, and a
		// stale cache should not block a post Discord would accept.
		permissions |= discord.PermissionViewChannel
		if !canPostSnippet(channel.Type(), permissions, locked, discord.PermissionEmbedLinks) {
			return "The bot needs permission to post here and Embed Links to send snippets."
		}
	}
	return ""
}

func parseSnippetManagementMention(ui *snippetUI, args []string) bool {
	if ui.Action == snippetList {
		for _, arg := range args {
			tag, tagged := strings.CutPrefix(strings.ToLower(arg), "tag:")
			if tagged && ui.Tag == "" && validSnippetName(tag) {
				ui.Tag = tag
			} else if !tagged && ui.Prefix == "" && validSnippetName(tag) {
				ui.Prefix = tag
			} else {
				return false
			}
		}
		return true
	}
	if ui.Action == snippetCreate && len(args) == 0 {
		return true
	}
	if len(args) != 1 {
		return false
	}
	ui.Name = normalizeSnippetName(args[0])
	return validSnippetName(ui.Name)
}

func parseSnippetMetadataMention(ui *snippetUI, group string, args []string) bool {
	if len(args) < 2 {
		return false
	}
	action := strings.ToLower(args[0])
	firstValue := normalizeSnippetName(args[1])
	switch {
	case group == "a" && (action == snippetAliasAdd || action == snippetAliasDrop) && len(args) == 3:
		ui.Action = snippetAliasGroup + "-" + action
	case group == "t" && (action == snippetCreate || action == snippetDelete) && len(args) == 2:
		ui.Action = snippetTagGroup + "-" + action
	case group == "t" && (action == snippetTagAttach || action == snippetTagDetach) && len(args) == 3:
		ui.Action = snippetTagGroup + "-" + action
	default:
		return false
	}
	if len(args) == 3 {
		ui.Name = firstValue
		if !validSnippetName(ui.Name) {
			return false
		}
	}
	ui.Value = normalizeSnippetName(args[len(args)-1])
	return validSnippetName(ui.Value)
}

func openMentionSnippetControl(ctx context.Context, database *db.DB, ui snippetUI, e *handler.ComponentEvent) error {
	switch ui.Action {
	case snippetCreate:
		return e.Modal(snippetCreateModal(ui.Name, "", 0))
	case snippetEdit:
		snippet, err := db.GetSnippet(ctx, database, ui.Guild.String(), ui.Name)
		if err != nil {
			return core.ReplyError(e, snippetErrorMessage(err))
		}
		ui.ID, ui.Revision = snippet.ID, snippet.Revision
		path, err := ui.store()
		if err != nil {
			return err
		}
		return e.Modal(snippetEditModal(path, snippet))
	case snippetList, snippetPreview:
		if err := e.DeferCreateMessage(true); err != nil {
			return err
		}
		var update discord.MessageUpdate
		var err error
		if ui.Action == snippetList {
			update, err = snippetPage(ctx, database, ui)
		} else {
			snippet, lookupErr := db.GetSnippet(ctx, database, ui.Guild.String(), ui.Name)
			if lookupErr != nil {
				return core.EditError(e, snippetErrorMessage(lookupErr))
			}
			update, err = snippetPreviewUpdate(ui, snippet, "")
		}
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		_, err = e.UpdateInteractionResponse(update)
		return err
	default:
		if err := e.DeferCreateMessage(true); err != nil {
			return err
		}
		return runSnippetManagement(e.Ctx, database, ui, e.ComponentInteraction, e.Client().Rest, e)
	}
}

func snippetEditModal(path string, snippet db.Snippet) discord.ModalCreate {
	// Discord caps modal titles at 45 characters. A name can use all 32, so
	// keep the prefix short rather than truncating the name.
	return discord.NewModalCreate(path+"edit", "Edit: "+snippet.Name,
		discord.NewLabel("Snippet text", discord.NewParagraphTextInput(snippetText).
			WithRequired(true).WithValue(snippet.Content).WithMaxLength(db.SnippetContentLimit)))
}

func submitSnippetEditModal(e *handler.ModalEvent) error {
	ui, failure := loadSnippetUI(e.Vars["token"], e.ModalSubmitInteraction)
	if failure != "" {
		return core.ReplyError(e, failure)
	}
	member := e.Member()
	if member == nil || ui.Action != snippetEdit || ui.ID == 0 || ui.Revision == 0 {
		return core.ReplyError(e, "This edit form is invalid.")
	}
	database := db.GlobalDB()
	if database == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	text := e.Data.Text(snippetText)
	if !validSnippetText(text) {
		return core.ReplyError(e, snippetTextError())
	}
	if err := e.Respond(discord.InteractionResponseTypeDeferredCreateMessage, discord.MessageCreate{Flags: discord.MessageFlagEphemeral}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.Ctx, 5*time.Second)
	defer cancel()
	var snippet db.Snippet
	err := writeSnippetAsMember(ctx, e.Client().Rest, ui.Guild, member, func(staff bool) error {
		var err error
		snippet, err = db.EditSnippetByID(ctx, database, ui.Guild.String(), ui.ID, ui.Revision, ui.User.String(), staff, text)
		return err
	})
	if errors.Is(err, db.ErrSnippetNotEditable) {
		return core.EditError(e, "The snippet changed, is gone, or you no longer have permission. Open the edit form again.")
	}
	if err != nil {
		return core.EditError(e, snippetErrorMessage(err))
	}
	return updateSnippetEmbed(e, "Updated snippet.", snippetEmbed(snippet, snippetOrange))
}
