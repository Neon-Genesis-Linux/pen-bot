package community

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/core"
	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

const (
	snippetCommand   = "snippet"
	snippetsCommand  = "snippets"
	snippetName      = "name"
	snippetText      = "text"
	snippetPrefix    = "prefix"
	snippetTagOption = "tag"

	snippetCreate  = "create"
	snippetPreview = "preview"
	snippetEdit    = "edit"
	snippetDelete  = "delete"
	snippetLock    = "lock"
	snippetUnlock  = "unlock"
	snippetList    = "list"

	snippetPageSize         = 20
	snippetAutocompleteSize = 25
	snippetStaffCachePrefix = "snippet:autocomplete:staff:"
	snippetStaffCacheTTL    = 30 * time.Second
	snippetStaffLookupLimit = 750 * time.Millisecond
	snippetUnavailable      = "Snippet storage is temporarily unavailable."
	snippetStaffUnavailable = "Couldn't verify your server-wide permissions. Try again shortly."
)

var (
	snippetNamePattern = regexp.MustCompile(`^[a-z0-9_-]+$`)
	snippetNoMentions  = discord.AllowedMentions{Parse: []discord.AllowedMentionType{}}
	errSnippetStaff    = errors.New("could not verify snippet staff permissions")
)

func registerSnippetCommands() {
	name := discord.ApplicationCommandOptionString{
		Name:        snippetName,
		Description: "Snippet name: A–Z, digits, hyphens or underscores",
		Required:    true,
		MinLength:   new(1),
		MaxLength:   new(db.SnippetNameLimit),
	}
	existingName := name
	existingName.Autocomplete = true
	text := discord.ApplicationCommandOptionString{
		Name:        snippetText,
		Description: "Text to save",
		Required:    true,
		MinLength:   new(1),
		MaxLength:   new(db.SnippetContentLimit),
	}
	optionalText := text
	optionalText.Required = false
	core.RegisterCommands(discord.SlashCommandCreate{
		Name:             snippetCommand,
		Description:      "Post a saved snippet in this channel",
		Contexts:         []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		IntegrationTypes: []discord.ApplicationIntegrationType{discord.ApplicationIntegrationTypeGuildInstall},
		Options:          []discord.ApplicationCommandOption{existingName},
	}, discord.SlashCommandCreate{
		Name:             snippetsCommand,
		Description:      "Find and manage reusable text in this server",
		Contexts:         []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		IntegrationTypes: []discord.ApplicationIntegrationType{discord.ApplicationIntegrationTypeGuildInstall},
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{
				Name: snippetCreate, Description: "Save a new snippet",
				Options: []discord.ApplicationCommandOption{
					name, optionalText,
					snippetRangeOption(snippetFirstMessage, "First message in this channel or forum post (link or ID)"),
					snippetRangeOption(snippetLastMessage, "Last message in this channel or forum post (link or ID)"),
				},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name: snippetPreview, Description: "Read a snippet privately without starting its cooldown",
				Options: []discord.ApplicationCommandOption{existingName},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name: snippetEdit, Description: "Replace a snippet's text",
				Options: []discord.ApplicationCommandOption{existingName, text},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name: snippetDelete, Description: "Delete a snippet",
				Options: []discord.ApplicationCommandOption{existingName},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name: snippetLock, Description: "Staff only: prevent the owner from changing a snippet",
				Options: []discord.ApplicationCommandOption{existingName},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name: snippetUnlock, Description: "Staff only: let the owner change a snippet again",
				Options: []discord.ApplicationCommandOption{existingName},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name: snippetList, Description: "Browse snippet names, owners and lock status",
				Options: []discord.ApplicationCommandOption{
					discord.ApplicationCommandOptionString{
						Name: snippetPrefix, Description: "Only show names starting with this text",
						MaxLength: new(db.SnippetNameLimit),
					},
					discord.ApplicationCommandOptionString{Name: snippetTagOption, Description: "Only show snippets with this tag", MaxLength: new(db.SnippetNameLimit), Autocomplete: true},
				},
			},
			snippetAliasOptions(existingName),
			snippetTagOptions(existingName),
		},
	})

	routeSnippetCommands(core.Mux())
	registerSnippetMessageImport()
	registerSnippetMentions()
}

func routeSnippetCommands(r handler.Router) {
	r.SlashCommand("/"+snippetCommand, handleSnippetPost)
	r.Autocomplete("/"+snippetCommand, autocompleteSnippetName)
	r.Route("/"+snippetsCommand, func(manage handler.Router) {
		for _, action := range []string{snippetPreview, snippetEdit, snippetDelete, snippetLock, snippetUnlock} {
			manage.SlashCommand("/"+action, handleSnippet)
			manage.Autocomplete("/"+action, autocompleteSnippetName)
		}
		manage.SlashCommand("/"+snippetCreate, handleSnippet)
		manage.SlashCommand("/"+snippetList, handleSnippetList)
		manage.Autocomplete("/"+snippetList, autocompleteSnippetTag)
		routeSnippetMetadata(manage)
	})
	r.ButtonComponent(snippetUIRoute+"{token}/{action}", handleSnippetUIButton)
	r.SelectMenuComponent(snippetUIRoute+"{token}/select", handleSnippetUISelect)
	r.Modal(snippetUIRoute+"{token}/edit", submitSnippetEditModal)
}

func normalizeSnippetName(input string) string {
	return strings.ToLower(strings.TrimSpace(input))
}

func validSnippetName(name string) bool {
	return len(name) <= db.SnippetNameLimit && snippetNamePattern.MatchString(name)
}

func handleSnippet(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	guildID, member := e.GuildID(), e.Member()
	if guildID == nil || member == nil {
		return core.ReplyError(e, "Snippets are only available in a server.")
	}
	database := db.GlobalDB()
	if database == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	if data.SubCommandName == nil {
		return core.ReplyError(e, "Choose a snippet subcommand.")
	}
	action := *data.SubCommandName
	name := normalizeSnippetName(data.String(snippetName))
	if !validSnippetName(name) {
		return core.ReplyError(e, fmt.Sprintf("Use 1–%d letters, digits, hyphens or underscores for the snippet name.", db.SnippetNameLimit))
	}
	if action == snippetCreate {
		return handleSnippetCreate(data, e, database, name)
	}
	if action == snippetDelete {
		return requestSnippetDelete(e, database, name)
	}
	if action == snippetLock || action == snippetUnlock {
		if e.Channel().MessageChannel == nil {
			return core.ReplyError(e, "Snippets are only available in a server channel.")
		}
		if err := e.DeferCreateMessage(true); err != nil {
			return err
		}
		ui := newSnippetUI(e.ApplicationCommandInteraction)
		ui.Action, ui.Name = action, name
		return runSnippetManagement(e.Ctx, database, ui, e.ApplicationCommandInteraction, e.Client().Rest, e)
	}

	content := data.String(snippetText)
	if action == snippetEdit && !validSnippetText(content) {
		return core.ReplyError(e, snippetTextError())
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.Ctx, 5*time.Second)
	defer cancel()

	actorID := member.User.ID.String()
	switch action {
	case snippetPreview:
		return previewSnippet(ctx, e, database, guildID.String(), name)
	case snippetEdit:
		var snippet db.Snippet
		err := writeSnippetAsMember(ctx, e.Client().Rest, *guildID, member, func(staff bool) error {
			var err error
			snippet, err = db.EditSnippet(ctx, database, guildID.String(), name, actorID, staff, content)
			return err
		})
		if err != nil {
			return core.EditError(e, snippetErrorMessage(err))
		}
		return updateSnippetEmbed(e, fmt.Sprintf("Updated snippet `%s`.", snippet.Name), snippetEmbed(snippet, snippetOrange))
	default:
		return core.EditError(e, "Unknown snippet subcommand.")
	}
}

func writeSnippetAsMember(ctx context.Context, api rest.Rest, guildID snowflake.ID, member *discord.ResolvedMember, write func(bool) error) error {
	// An unlocked owner edit or delete does not need a Discord REST lookup.
	err := write(false)
	if !errors.Is(err, db.ErrSnippetNotEditable) {
		return err
	}
	staff, staffErr := snippetStaff(ctx, api, guildID, member)
	if staffErr != nil {
		return staffErr
	}
	if !staff {
		return err
	}
	return write(true)
}

func snippetStaff(ctx context.Context, api rest.Rest, guildID snowflake.ID, member *discord.ResolvedMember) (bool, error) {
	roles, err := loadSnippetStaffRoles(ctx, api, guildID)
	if err != nil {
		return false, err
	}
	return roles.allows(guildID, member), nil
}

type snippetStaffRoles struct {
	OwnerID snowflake.ID
	RoleIDs []snowflake.ID
}

func (roles snippetStaffRoles) allows(guildID snowflake.ID, member *discord.ResolvedMember) bool {
	if roles.OwnerID != 0 && member.User.ID == roles.OwnerID {
		return true
	}
	for _, roleID := range roles.RoleIDs {
		if roleID == guildID || slices.Contains(member.RoleIDs, roleID) {
			return true
		}
	}
	return false
}

func loadSnippetStaffRoles(ctx context.Context, api rest.Rest, guildID snowflake.ID) (snippetStaffRoles, error) {
	// Permissions on the interaction include channel overwrites. Resolve the
	// member's server-wide authority from the guild's roles and owner instead.
	guild, err := api.GetGuild(guildID, false, rest.WithCtx(ctx))
	if err != nil {
		return snippetStaffRoles{}, fmt.Errorf("%w: %w", errSnippetStaff, err)
	}
	if guild == nil {
		return snippetStaffRoles{}, errSnippetStaff
	}
	roles := snippetStaffRoles{OwnerID: guild.OwnerID, RoleIDs: nil}
	for _, role := range guild.Roles {
		if role.Permissions.Has(discord.PermissionManageMessages) || role.Permissions.Has(discord.PermissionAdministrator) {
			roles.RoleIDs = append(roles.RoleIDs, role.ID)
		}
	}
	return roles, nil
}

func snippetAutocompleteStaff(ctx context.Context, api rest.Rest, guildID snowflake.ID, member *discord.ResolvedMember) bool {
	// Suggestions may be briefly stale. Staff writes always resolve fresh roles.
	key := snippetStaffCachePrefix + guildID.String()
	if raw, ok := db.GetCacheEntry(key); ok {
		var roles snippetStaffRoles
		if err := json.Unmarshal(raw, &roles); err == nil {
			return roles.allows(guildID, member)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, snippetStaffLookupLimit)
	defer cancel()
	roles, err := loadSnippetStaffRoles(ctx, api, guildID)
	if err != nil {
		slog.Debug("could not check snippet autocomplete permissions", "error", err)
		return false
	}
	raw, err := json.Marshal(roles)
	if err == nil {
		db.SetCacheEntry(key, raw, snippetStaffCacheTTL)
	}
	return roles.allows(guildID, member)
}

func previewSnippet(ctx context.Context, e *handler.CommandEvent, database *db.DB, guildID, name string) error {
	snippet, err := db.GetSnippet(ctx, database, guildID, name)
	if err != nil {
		return core.EditError(e, snippetErrorMessage(err))
	}
	if e.Channel().MessageChannel == nil {
		return core.EditError(e, "Couldn't open this snippet outside a server channel.")
	}
	update, err := snippetPreviewUpdate(newSnippetUI(e.ApplicationCommandInteraction), snippet, "")
	if err != nil {
		return err
	}
	_, err = e.UpdateInteractionResponse(update)
	return err
}

func handleSnippetPost(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	guildID := e.GuildID()
	if guildID == nil || e.Member() == nil {
		return core.ReplyError(e, "Snippets are only available in a server.")
	}
	database := db.GlobalDB()
	if database == nil {
		return core.ReplyError(e, snippetUnavailable)
	}
	name := normalizeSnippetName(data.String(snippetName))
	if !validSnippetName(name) {
		return core.ReplyError(e, fmt.Sprintf("Use 1–%d letters, digits, hyphens or underscores for the snippet name.", db.SnippetNameLimit))
	}
	if failure := snippetPostingFailure(e.Client().Caches, e.ApplicationCommandInteraction); failure != "" {
		return core.ReplyError(e, failure)
	}
	// Acknowledge before touching SQLite: a contended claim must not make the
	// interaction miss Discord's three-second response deadline.
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.Ctx, 2*time.Second)
	defer cancel()
	snippet, err := db.ClaimSnippetByName(ctx, database, guildID.String(), name)
	if err != nil {
		return core.EditError(e, snippetErrorMessage(err))
	}
	postCtx, cancelPost := context.WithTimeout(e.Ctx, 5*time.Second)
	defer cancelPost()
	if _, err := e.Client().Rest.CreateMessage(e.Channel().ID(), snippetPostMessage(snippet), rest.WithCtx(postCtx)); err != nil {
		return core.EditError(e, "Couldn't post the snippet here. The short cooldown still applies.")
	}
	return updateSnippetResponse(e, "Snippet posted.")
}

func autocompleteSnippetName(e *handler.AutocompleteEvent) error {
	choices := []discord.AutocompleteChoice{}
	guildID, member, database := e.GuildID(), e.Member(), db.GlobalDB()
	prefix := normalizeSnippetName(e.Data.Focused().String())
	if guildID != nil && member != nil && database != nil && (prefix == "" || validSnippetName(prefix)) {
		choices = findSnippetChoices(e, database, *guildID, member, prefix)
	}
	return e.Respond(discord.InteractionResponseTypeAutocompleteResult, discord.AutocompleteResult{Choices: choices})
}

func findSnippetChoices(e *handler.AutocompleteEvent, database *db.DB, guildID snowflake.ID, member *discord.ResolvedMember, prefix string) []discord.AutocompleteChoice {
	choices := make([]discord.AutocompleteChoice, 0, snippetAutocompleteSize)
	ctx, cancel := context.WithTimeout(e.Ctx, 2*time.Second)
	defer cancel()
	filter := db.SnippetFilter{Prefix: prefix, After: "", Before: "", OwnerID: "", Locked: nil, Tag: ""}
	if e.Data.SubCommandName != nil {
		switch action := *e.Data.SubCommandName; action {
		case snippetEdit, snippetDelete, snippetLock, snippetUnlock, snippetAliasAdd, snippetAliasDrop, snippetTagAttach, snippetTagDetach:
			staff := snippetAutocompleteStaff(ctx, e.Client().Rest, guildID, member)
			if action == snippetLock || action == snippetUnlock {
				if !staff {
					return choices
				}
				filter.Locked = new(action == snippetUnlock)
			} else if !staff {
				filter.OwnerID = member.User.ID.String()
				filter.Locked = new(false)
			}
		}
	}
	snippets, err := db.ListSnippets(ctx, database, guildID.String(), filter, snippetAutocompleteSize)
	if err != nil {
		slog.Error("failed to find snippet names", "error", err)
		return choices
	}
	for _, snippet := range snippets {
		label := snippet.Name
		if snippet.MatchingAlias != "" {
			label = snippet.MatchingAlias + " → " + snippet.Name
		}
		choices = append(choices, discord.AutocompleteChoiceString{Name: label, Value: snippet.Name})
	}
	return choices
}

func validSnippetText(content string) bool {
	return strings.TrimSpace(content) != "" && !strings.ContainsRune(content, 0) &&
		utf8.RuneCountInString(content) <= db.SnippetContentLimit
}

func snippetTextError() string {
	return fmt.Sprintf("Enter snippet text between 1 and %d characters without null characters.", db.SnippetContentLimit)
}

func updateSnippetResponse(e core.InteractionResponder, content string) error {
	return updateSnippetEmbed(e, "", snippetNotice(content, snippetOrange))
}

func updateSnippetEmbed(e core.InteractionResponder, content string, embed discord.Embed) error {
	_, err := e.UpdateInteractionResponse(snippetEmbedUpdate(content, embed, nil))
	return err
}

func snippetErrorMessage(err error) string {
	var conflict *db.SnippetNameConflict
	switch {
	case errors.As(err, &conflict):
		if conflict.Name == conflict.Canonical {
			return fmt.Sprintf("`%s` is already a snippet name. Choose a different name.", conflict.Name)
		}
		return fmt.Sprintf("`%s` already points to `%s`. Choose a different name or remove the existing alias first.", conflict.Name, conflict.Canonical)
	case errors.Is(err, db.ErrSnippetTagNotFound):
		return "That tag does not exist. Create it with `/snippets tag create` first."
	case errors.Is(err, db.ErrSnippetAliasNotFound):
		return "That alias does not point to this snippet."
	case errors.Is(err, db.ErrSnippetMetadataLimit):
		return fmt.Sprintf("A snippet can have at most %d aliases and %d tags.", db.SnippetMetadataLimit, db.SnippetMetadataLimit)
	case errors.Is(err, db.ErrSnippetExists):
		return "A snippet with that name already exists in this server."
	case errors.Is(err, db.ErrSnippetNotEditable):
		return "That snippet does not exist, or you cannot change it. Members can change only their own unlocked snippets."
	case errors.Is(err, db.ErrSnippetNotFound):
		return "That snippet does not exist in this server."
	case errors.Is(err, db.ErrSnippetOnCooldown):
		return fmt.Sprintf("That snippet was just posted. Wait %s between posts of the same snippet.", core.FormatDuration(db.SnippetCooldown))
	case errors.Is(err, errSnippetStaff):
		slog.Warn("snippet permission lookup failed", "error", err)
		return snippetStaffUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		slog.Warn("snippet request timed out", "error", err)
		return "That took too long. Try again."
	case errors.Is(err, context.Canceled):
		slog.Debug("snippet request canceled", "error", err)
		return "That request was cancelled. Try again."
	default:
		slog.Error("snippet storage error", "error", err)
		return snippetUnavailable
	}
}
