package community

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

const (
	snippetAliasGroup = "alias"
	snippetTagGroup   = "tag"
	snippetAliasAdd   = "add"
	snippetAliasDrop  = "remove"
	snippetTagAttach  = "attach"
	snippetTagDetach  = "detach"
	snippetTagCreate  = "tag-create"
	snippetTagDelete  = "tag-delete"

	snippetAliasAddAction  = snippetAliasGroup + "-" + snippetAliasAdd
	snippetAliasDropAction = snippetAliasGroup + "-" + snippetAliasDrop
	snippetTagAttachAction = snippetTagGroup + "-" + snippetTagAttach
	snippetTagDetachAction = snippetTagGroup + "-" + snippetTagDetach
)

func snippetAliasOptions(target discord.ApplicationCommandOptionString) discord.ApplicationCommandOptionSubCommandGroup {
	alias := discord.ApplicationCommandOptionString{Name: snippetAliasGroup, Description: "Alias to add or remove", Required: true, MaxLength: new(db.SnippetNameLimit)}
	return discord.ApplicationCommandOptionSubCommandGroup{
		Name: snippetAliasGroup, Description: "Manage alternate names for snippets",
		Options: []discord.ApplicationCommandOptionSubCommand{
			{Name: snippetAliasAdd, Description: "Add an alias for a snippet", Options: []discord.ApplicationCommandOption{target, alias}},
			{Name: snippetAliasDrop, Description: "Remove an alias without deleting its snippet", Options: []discord.ApplicationCommandOption{target, alias}},
		},
	}
}

func snippetTagOptions(target discord.ApplicationCommandOptionString) discord.ApplicationCommandOptionSubCommandGroup {
	tag := discord.ApplicationCommandOptionString{Name: snippetTagOption, Description: "Guild tag name", Required: true, MaxLength: new(db.SnippetNameLimit)}
	existingTag := tag
	existingTag.Autocomplete = true
	return discord.ApplicationCommandOptionSubCommandGroup{
		Name: snippetTagGroup, Description: "Create and assign tags for discovery",
		Options: []discord.ApplicationCommandOptionSubCommand{
			{Name: snippetCreate, Description: "Create a reusable tag for this server", Options: []discord.ApplicationCommandOption{tag}},
			{Name: snippetTagAttach, Description: "Attach a tag to a snippet", Options: []discord.ApplicationCommandOption{target, existingTag}},
			{Name: snippetTagDetach, Description: "Detach a tag from a snippet", Options: []discord.ApplicationCommandOption{target, existingTag}},
			{Name: snippetDelete, Description: "Staff only: delete a tag from the server and all snippets", Options: []discord.ApplicationCommandOption{existingTag}},
		},
	}
}

func routeSnippetMetadata(r handler.Router) {
	r.Route("/"+snippetAliasGroup, func(alias handler.Router) {
		for _, action := range []string{snippetAliasAdd, snippetAliasDrop} {
			alias.SlashCommand("/"+action, handleSnippetMetadata)
			alias.Autocomplete("/"+action, autocompleteSnippetName)
		}
	})
	r.Route("/"+snippetTagGroup, func(tag handler.Router) {
		tag.SlashCommand("/"+snippetCreate, handleSnippetMetadata)
		tag.SlashCommand("/"+snippetDelete, handleSnippetMetadata)
		tag.Autocomplete("/"+snippetDelete, autocompleteSnippetTag)
		for _, action := range []string{snippetTagAttach, snippetTagDetach} {
			tag.SlashCommand("/"+action, handleSnippetMetadata)
			tag.Autocomplete("/"+action, autocompleteSnippetTag)
		}
	})
}

func autocompleteSnippetTag(e *handler.AutocompleteEvent) error {
	focused := e.Data.Focused()
	if focused.Name == snippetName {
		return autocompleteSnippetName(e)
	}
	choices := make([]discord.AutocompleteChoice, 0, snippetAutocompleteSize)
	guild, database := e.GuildID(), db.GlobalDB()
	prefix := normalizeSnippetName(focused.String())
	if guild != nil && database != nil && (prefix == "" || validSnippetName(prefix)) {
		ctx, cancel := context.WithTimeout(e.Ctx, 2*time.Second)
		defer cancel()
		tags, err := db.ListSnippetTags(ctx, database, guild.String(), prefix, snippetAutocompleteSize)
		if err != nil {
			slog.Debug("snippet tag autocomplete failed", "error", err)
		}
		for _, tag := range tags {
			choices = append(choices, discord.AutocompleteChoiceString{Name: tag, Value: tag})
		}
	}
	return e.Respond(discord.InteractionResponseTypeAutocompleteResult, discord.AutocompleteResult{Choices: choices})
}

func handleSnippetMetadata(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if e.GuildID() == nil || e.Member() == nil || e.Channel().MessageChannel == nil {
		return core.ReplyError(e, "Snippets are only available in a server channel.")
	}
	database := db.GlobalDB()
	if database == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	if data.SubCommandGroupName == nil || data.SubCommandName == nil {
		return core.ReplyError(e, "Choose an alias or tag action.")
	}
	ui := newSnippetUI(e.ApplicationCommandInteraction)
	ui.Action = *data.SubCommandGroupName + "-" + *data.SubCommandName
	ui.Name = normalizeSnippetName(data.String(snippetName))
	ui.Value = normalizeSnippetName(data.String(*data.SubCommandGroupName))
	if !validSnippetName(ui.Value) || ((ui.Action != snippetTagCreate && ui.Action != snippetTagDelete) && !validSnippetName(ui.Name)) {
		return core.ReplyError(e, "Use 1–32 letters, digits, hyphens or underscores for names, aliases and tags.")
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	return runSnippetManagement(e.Ctx, database, ui, e.ApplicationCommandInteraction, e.Client().Rest, e)
}

func requestSnippetDelete(e *handler.CommandEvent, database *db.DB, name string) error {
	if e.Channel().MessageChannel == nil {
		return core.ReplyError(e, "Snippets are only available in a server channel.")
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	ui := newSnippetUI(e.ApplicationCommandInteraction)
	ui.Action, ui.Name = snippetDelete, name
	return runSnippetManagement(e.Ctx, database, ui, e.ApplicationCommandInteraction, e.Client().Rest, e)
}

func runSnippetManagement(ctx context.Context, database *db.DB, ui snippetUI, interaction discord.Interaction, api rest.Rest, e core.InteractionResponder) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	guild, actor := ui.Guild.String(), ui.User.String()
	member := interaction.Member()
	if member == nil {
		return core.EditError(e, "Snippets are only available in a server.")
	}
	var metadata db.SnippetMetadataAction
	var info string
	switch ui.Action {
	case snippetAliasAddAction:
		metadata, info = db.AddSnippetAlias, "Alias added."
	case snippetAliasDropAction:
		metadata, info = db.RemoveSnippetAlias, "Alias removed and available to reuse."
	case snippetTagAttachAction:
		metadata, info = db.AttachSnippetTag, "Tag attached."
	case snippetTagDetachAction:
		metadata, info = db.DetachSnippetTag, "Tag detached."
	case snippetTagCreate:
		created, err := db.CreateSnippetTag(ctx, database, guild, ui.Value)
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		if !created {
			return updateSnippetResponse(e, fmt.Sprintf("Tag `%s` already exists and can be attached to snippets.", ui.Value))
		}
		return updateSnippetEmbed(e, "", snippetNotice(fmt.Sprintf("Created tag `%s`. Use `/snippets tag attach` to apply it.", ui.Value), snippetGreen))
	case snippetTagDelete:
		staff, err := snippetStaff(ctx, api, ui.Guild, member)
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		if !staff {
			return core.EditError(e, "Only server staff can delete a tag for the whole server.")
		}
		id, count, err := db.GetSnippetTagUsage(ctx, database, guild, ui.Value)
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		ui.ID, ui.TagAssignmentCount = id, count
		return snippetConfirmation(e, ui, fmt.Sprintf("Delete tag `%s` from this server? It will be removed from %d snippets.", ui.Value, count))
	case snippetDelete:
		snippet, err := db.GetSnippet(ctx, database, guild, ui.Name)
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		if snippet.Name != ui.Name {
			return core.EditError(e, fmt.Sprintf("`%s` is an alias for `%s`. Use `/snippets alias remove` to free it, or give the canonical name to delete the snippet.", ui.Name, snippet.Name))
		}
		if snippet.Locked || snippet.OwnerID != actor {
			staff, err := snippetStaff(ctx, api, ui.Guild, member)
			if err != nil {
				return core.EditError(e, snippetErrorMessage(err))
			}
			if !staff {
				return core.EditError(e, snippetErrorMessage(db.ErrSnippetNotEditable))
			}
		}
		ui.ID, ui.Revision = snippet.ID, snippet.Revision
		return snippetConfirmation(e, ui, fmt.Sprintf("Delete snippet `%s` and free all %d of its aliases?", snippet.Name, len(snippet.Aliases)))
	case snippetLock, snippetUnlock:
		staff, err := snippetStaff(ctx, api, ui.Guild, member)
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		if !staff {
			return core.EditError(e, "You need server-wide Manage Messages permission to lock or unlock snippets.")
		}
		snippet, err := db.SetSnippetLocked(ctx, database, guild, ui.Name, ui.Action == snippetLock)
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		result := "Unlocked"
		if snippet.Locked {
			result = "Locked"
		}
		return updateSnippetEmbed(e, fmt.Sprintf("%s snippet `%s`.", result, snippet.Name), snippetEmbed(snippet, snippetOrange))
	default:
		return core.EditError(e, "Unknown snippet action.")
	}
	var snippet db.Snippet
	var changed bool
	err := writeSnippetAsMember(ctx, api, ui.Guild, member, func(staff bool) error {
		var err error
		snippet, changed, err = db.ChangeSnippetMetadata(ctx, database, guild, ui.Name, actor, ui.Value, staff, metadata)
		return err
	})
	if err != nil {
		return core.EditError(e, snippetErrorMessage(err))
	}
	color := snippetOrange
	switch {
	case !changed:
		info = "No change was needed."
		if metadata == db.AddSnippetAlias {
			info = fmt.Sprintf("`%s` already points to `%s`.", ui.Value, snippet.Name)
		}
	case metadata == db.AddSnippetAlias:
		color = snippetGreen
	case metadata == db.RemoveSnippetAlias || metadata == db.DetachSnippetTag:
		color = snippetRed
	}
	return updateSnippetEmbed(e, info, snippetEmbed(snippet, color))
}

func snippetConfirmation(e core.InteractionResponder, ui snippetUI, text string) error {
	path, err := ui.store()
	if err != nil {
		return err
	}
	_, err = e.UpdateInteractionResponse(snippetEmbedUpdate("", snippetNotice(text, snippetRed),
		[]discord.LayoutComponent{discord.NewActionRow(
			discord.NewDangerButton("Delete", path+"confirm"), discord.NewSecondaryButton("Cancel", path+"cancel"),
		)}))
	return err
}

func confirmSnippetAction(database *db.DB, ui snippetUI, e *handler.ComponentEvent) error {
	member := e.Member()
	if member == nil {
		return core.ReplyError(e, "Snippets are only available in a server.")
	}
	if err := e.DeferUpdateMessage(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.Ctx, 5*time.Second)
	defer cancel()
	guild := ui.Guild.String()
	var notice string
	switch ui.Action {
	case snippetDelete:
		err := writeSnippetAsMember(ctx, e.Client().Rest, ui.Guild, member, func(staff bool) error {
			return db.DeleteSnippetByID(ctx, database, guild, ui.ID, ui.Revision, ui.User.String(), staff)
		})
		if errors.Is(err, db.ErrSnippetNotEditable) {
			return core.EditError(e, "The snippet changed, is gone, or you no longer have permission. Run the delete command again.")
		}
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		notice = fmt.Sprintf("Deleted snippet `%s` and freed its aliases.", ui.Name)
	case snippetTagDelete:
		staff, err := snippetStaff(ctx, e.Client().Rest, ui.Guild, member)
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		if !staff {
			return core.EditError(e, "Only server staff can delete a tag for the whole server.")
		}
		if err := db.DeleteSnippetTag(ctx, database, guild, ui.ID, ui.TagAssignmentCount); errors.Is(err, db.ErrSnippetChanged) {
			return core.EditError(e, "The tag or its assignment count changed. Run the tag delete command again.")
		} else if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		notice = fmt.Sprintf("Deleted tag `%s` and removed its assignments.", ui.Value)
	default:
		return core.EditError(e, "This delete confirmation is invalid.")
	}
	return updateSnippetEmbed(e, "", snippetNotice(notice, snippetRed))
}
