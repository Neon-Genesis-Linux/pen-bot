package community

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

const (
	snippetMessageCommand = "Save as snippet"
	snippetImportModal    = "/snippet-create/"
	snippetFirstMessage   = "first_message"
	snippetLastMessage    = "last_message"
	snippetHistoryPage    = 25
)

var (
	errSnippetRangeBounds = errors.New("the first message was not found in the range")
	errSnippetRangeText   = errors.New("a message has no available text")
	errSnippetRangeLength = errors.New("combined message text is too long")
)

func registerSnippetMessageImport() {
	core.RegisterIntents(gateway.IntentMessageContent)
	core.RegisterCommands(discord.MessageCommandCreate{
		Name:             snippetMessageCommand,
		Contexts:         []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		IntegrationTypes: []discord.ApplicationIntegrationType{discord.ApplicationIntegrationTypeGuildInstall},
	})
	core.Mux().MessageCommand("/"+snippetMessageCommand, openSnippetMessageModal)
	core.Mux().Modal(snippetImportModal+"{selected}", submitSnippetModal)
}

func snippetRangeOption(name, description string) discord.ApplicationCommandOptionString {
	return discord.ApplicationCommandOptionString{Name: name, Description: description, MaxLength: new(120)}
}

func snippetCreateModal(name, text string, selected snowflake.ID) discord.ModalCreate {
	textHint := "Saved snippets can be read and posted by any member of this server."
	if selected != 0 && text == "" {
		textHint = "Selected text is empty or too long. Enter short text to share with this server."
	}
	modal := discord.NewModalCreate(snippetImportModal+selected.String(), "Create server-wide snippet",
		discord.NewLabel("Snippet name", discord.NewShortTextInput(snippetName).
			WithMaxLength(db.SnippetNameLimit).WithRequired(true).WithValue(name)),
		discord.NewLabel("Snippet text", discord.NewParagraphTextInput(snippetText).
			WithMaxLength(db.SnippetContentLimit).WithRequired(false).WithValue(text)).
			WithDescription(textHint),
	)
	lastHint := "Required when importing a range."
	if selected != 0 {
		lastHint = "Defaults to the selected message."
	}
	return modal.AddComponents(
		discord.NewLabel("Range: first message link or ID", discord.NewShortTextInput(snippetFirstMessage).
			WithMaxLength(120).WithRequired(false)).
			WithDescription("Optional. A range replaces the text above and must be in this channel or forum post."),
		discord.NewLabel("Range: last message link or ID", discord.NewShortTextInput(snippetLastMessage).
			WithMaxLength(120).WithRequired(false)).WithDescription(lastHint),
	)
}

func openSnippetMessageModal(data discord.MessageCommandInteractionData, e *handler.CommandEvent) error {
	if e.GuildID() == nil || e.Member() == nil {
		return core.ReplyError(e, "Snippets are only available in a server.")
	}
	if db.GlobalDB() == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	message := data.TargetMessage()
	channel := e.Channel()
	if channel.MessageChannel == nil || message.ID == 0 || message.ChannelID != channel.ID() {
		return core.ReplyError(e, "Couldn't read the selected message in this channel.")
	}
	text := message.Content
	if !validSnippetText(text) {
		text = ""
	}
	return e.Modal(snippetCreateModal("", text, message.ID))
}

func handleSnippetCreate(data discord.SlashCommandInteractionData, e *handler.CommandEvent, database *db.DB, name string) error {
	text, hasText := data.OptString(snippetText)
	first, last := data.String(snippetFirstMessage), data.String(snippetLastMessage)
	if !hasText && first == "" && last == "" {
		return e.Modal(snippetCreateModal(name, "", 0))
	}
	if hasText && (first != "" || last != "") {
		return core.ReplyError(e, "Supply either text or a message range.")
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	return saveSnippetInput(e.Ctx, e, e.ApplicationCommandInteraction, e.Client().Rest, database, name, text, first, last, 0)
}

func submitSnippetModal(e *handler.ModalEvent) error {
	if e.GuildID() == nil || e.Member() == nil {
		return core.ReplyError(e, "Snippets are only available in a server.")
	}
	database := db.GlobalDB()
	if database == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	name := normalizeSnippetName(e.Data.Text(snippetName))
	if !validSnippetName(name) {
		return core.ReplyError(e, fmt.Sprintf("Use 1–%d letters, digits, hyphens or underscores for the snippet name.", db.SnippetNameLimit))
	}
	if err := e.Respond(discord.InteractionResponseTypeDeferredCreateMessage,
		discord.MessageCreate{Flags: discord.MessageFlagEphemeral}); err != nil {
		return err
	}
	selected, _ := snowflake.Parse(e.Vars["selected"])
	return saveSnippetInput(e.Ctx, e, e.ModalSubmitInteraction, e.Client().Rest, database, name,
		e.Data.Text(snippetText), e.Data.Text(snippetFirstMessage), e.Data.Text(snippetLastMessage), selected)
}

func saveSnippetInput(ctx context.Context, e core.InteractionResponder, interaction discord.Interaction,
	api rest.Rest, database *db.DB, name, text, first, last string, selected snowflake.ID,
) error {
	guildID, member := interaction.GuildID(), interaction.Member()
	if guildID == nil || member == nil {
		return core.EditError(e, "Snippets are only available in a server.")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if first != "" || last != "" {
		var failure string
		rangeCtx, cancelRange := context.WithTimeout(ctx, 4*time.Second)
		text, failure = importSnippetRange(rangeCtx, interaction, api, *guildID, member.Permissions, first, last, selected)
		cancelRange()
		if failure != "" {
			return core.EditError(e, failure)
		}
	}
	if !validSnippetText(text) {
		return core.EditError(e, snippetTextError())
	}
	if err := db.CreateSnippet(ctx, database, guildID.String(), name, member.User.ID.String(), text); err != nil {
		return core.EditError(e, snippetErrorMessage(err))
	}
	snippet, err := db.GetSnippet(ctx, database, guildID.String(), name)
	if err != nil {
		return core.EditError(e, snippetErrorMessage(err))
	}
	return updateSnippetEmbed(e, fmt.Sprintf("Created snippet `%s`.", name), snippetEmbed(snippet, snippetGreen))
}

func importSnippetRange(ctx context.Context, interaction discord.Interaction, api rest.Rest,
	guildID snowflake.ID, permissions discord.Permissions, first, last string, selected snowflake.ID,
) (string, string) {
	channel, botPermissions := interaction.Channel(), interaction.AppPermissions()
	if channel.MessageChannel == nil || !canReadSnippetHistory(permissions) ||
		botPermissions == nil || !canReadSnippetHistory(*botPermissions) {
		return "", "You and the bot need View Channel and Read Message History to import a range."
	}
	channelID := channel.ID()
	firstID := snippetMessageID(first, guildID, channelID)
	lastID := selected
	if strings.TrimSpace(last) != "" {
		lastID = snippetMessageID(last, guildID, channelID)
	}
	if firstID == 0 || lastID == 0 || firstID > lastID {
		return "", "Enter the first and last message links or IDs from this channel or forum post, oldest first."
	}
	text, err := readSnippetRange(ctx, api, channelID, firstID, lastID)
	switch {
	case err == nil:
		return text, ""
	case errors.Is(err, errSnippetRangeBounds):
		return "", "Both endpoints must still exist in this channel or forum post."
	case errors.Is(err, errSnippetRangeLength):
		return "", fmt.Sprintf("This range exceeds %d characters. Choose a shorter range.", db.SnippetContentLimit)
	case errors.Is(err, context.DeadlineExceeded):
		return "", "Reading the message range timed out. Try again or choose a shorter range."
	case errors.Is(err, errSnippetRangeText):
		return "", "A message in the range has no readable text. Attachments and embeds are not imported."
	default:
		slog.Debug("could not read snippet message range", "error", err)
		return "", "Couldn't read the message range. Check that both messages still exist and try again."
	}
}

func canReadSnippetHistory(permissions discord.Permissions) bool {
	return permissions.Has(discord.PermissionAdministrator) ||
		permissions.Has(discord.PermissionViewChannel, discord.PermissionReadMessageHistory)
}

func snippetMessageID(input string, guildID, channelID snowflake.ID) snowflake.ID {
	input = strings.TrimSpace(input)
	if path, ok := strings.CutPrefix(input, "https://discord.com/channels/"); ok {
		expected := guildID.String() + "/" + channelID.String() + "/"
		input, ok = strings.CutPrefix(path, expected)
		if !ok {
			return 0
		}
	}
	id, err := snowflake.Parse(input)
	if err != nil {
		return 0
	}
	return id
}

func readSnippetRange(ctx context.Context, api rest.Rest, channelID, firstID, lastID snowflake.ID) (string, error) {
	last, err := api.GetMessage(channelID, lastID, rest.WithCtx(ctx))
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	if last == nil || last.ID != lastID || last.ChannelID != channelID {
		return "", errSnippetRangeBounds
	}
	page := []discord.Message{*last}
	var parts []string
	var length int
	var before snowflake.ID
	for {
		cursor := before
		slices.SortFunc(page, func(a, b discord.Message) int { return cmp.Compare(b.ID, a.ID) })
		for _, message := range page {
			if message.ChannelID != channelID || (before != 0 && message.ID >= before) {
				continue
			}
			if message.ID < firstID {
				return "", errSnippetRangeBounds
			}
			if strings.TrimSpace(message.Content) == "" {
				return "", errSnippetRangeText
			}
			if len(parts) > 0 {
				length += 2 // Blank line between messages.
			}
			length += utf8.RuneCountInString(message.Content)
			if length > db.SnippetContentLimit {
				return "", errSnippetRangeLength
			}
			parts = append(parts, message.Content)
			before = message.ID
			if before == firstID {
				slices.Reverse(parts)
				return strings.Join(parts, "\n\n"), nil
			}
		}
		if before == cursor {
			return "", errSnippetRangeBounds
		}
		var err error
		page, err = api.GetMessages(channelID, 0, before, 0, snippetHistoryPage, rest.WithCtx(ctx))
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", err
		}
	}
}
