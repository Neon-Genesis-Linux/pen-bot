package db_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

func TestSnippetAliasesAndTagsUseCanonicalIdentity(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	const guild, owner = "guild", "owner"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.CreateSnippet(ctx, database, guild, "source", owner, "text"))
	must(db.CreateSnippet(ctx, database, guild, "other", owner, "other text"))
	must(db.CreateSnippet(ctx, database, "elsewhere", "redirect", owner, "other guild"))
	change := func(target, value string, action db.SnippetMetadataAction) db.Snippet {
		t.Helper()
		snippet, changed, err := db.ChangeSnippetMetadata(ctx, database, guild, target, owner, value, false, action)
		if err != nil || !changed {
			t.Fatalf("change %s %s: changed=%v, err=%v", target, value, changed, err)
		}
		return snippet
	}
	change("source", "redirect", db.AddSnippetAlias)
	original := change("redirect", "redirect-two", db.AddSnippetAlias)
	if !slices.Equal(original.Aliases, []string{"redirect", "redirect-two"}) || original.Name != "source" {
		t.Fatalf("incorrect canonical aliases: %+v", original)
	}
	_, _, err := db.ChangeSnippetMetadata(ctx, database, guild, "other", owner, "redirect", true, db.AddSnippetAlias)
	var conflict *db.SnippetNameConflict
	if !errors.As(err, &conflict) || conflict.Canonical != "source" {
		t.Fatalf("alias collision = %v", err)
	}
	if err := db.CreateSnippet(ctx, database, guild, "redirect", owner, "unused"); !errors.As(err, &conflict) {
		t.Fatalf("canonical/alias collision = %v", err)
	}
	_, err = db.CreateSnippetTag(ctx, database, guild, "guide")
	must(err)
	tagged := change("redirect-two", "guide", db.AttachSnippetTag)
	page, err := db.ListSnippets(ctx, database, guild, db.SnippetFilter{Prefix: "redir", Tag: "guide"}, 20)
	if err != nil || len(page) != 1 || page[0].ID != tagged.ID {
		t.Fatalf("alias and tag search = %+v, %v", page, err)
	}
	locked, err := db.SetSnippetLocked(ctx, database, guild, "source", true)
	must(err)
	stillLocked, err := db.SetSnippetLocked(ctx, database, guild, "redirect", true)
	must(err)
	if stillLocked.Revision != locked.Revision || stillLocked.ID != locked.ID {
		t.Fatalf("locking through an alias again changed identity or revision: %+v, %+v", locked, stillLocked)
	}
	_, _, err = db.ChangeSnippetMetadata(ctx, database, guild, "source", owner, "redirect", false, db.RemoveSnippetAlias)
	if !errors.Is(err, db.ErrSnippetNotEditable) {
		t.Fatalf("locked alias removal by owner = %v", err)
	}
	_, err = db.SetSnippetLocked(ctx, database, guild, "source", false)
	must(err)
	current := change("source", "redirect", db.RemoveSnippetAlias)
	claimed, err := db.ClaimSnippetByID(ctx, database, guild, current.ID, original.Revision)
	if !errors.Is(err, db.ErrSnippetChanged) || !slices.Equal(claimed.Aliases, []string{"redirect-two"}) {
		t.Fatalf("stale preview = %+v, %v", claimed, err)
	}
	must(db.CreateSnippet(ctx, database, guild, "redirect", owner, "reclaimed"))
	claimed, err = db.ClaimSnippetByName(ctx, database, guild, "redirect-two")
	if err != nil || claimed.ID != current.ID {
		t.Fatalf("remaining alias claim = %+v, %v", claimed, err)
	}
	if _, err := db.ClaimSnippetByName(ctx, database, guild, "source"); !errors.Is(err, db.ErrSnippetOnCooldown) {
		t.Fatalf("canonical claim after alias = %v", err)
	}
	tagID, tagCount, err := db.GetSnippetTagUsage(ctx, database, guild, "guide")
	must(err)
	must(db.DeleteSnippetTag(ctx, database, guild, tagID, tagCount))
	afterTagDelete, err := db.GetSnippetByID(ctx, database, guild, current.ID)
	if err != nil || len(afterTagDelete.Tags) != 0 || afterTagDelete.Revision == current.Revision {
		t.Fatalf("tag cascade = %+v, %v", afterTagDelete, err)
	}
	must(db.DeleteSnippetByID(ctx, database, guild, afterTagDelete.ID, afterTagDelete.Revision, owner, false))
	if _, err := db.GetSnippet(ctx, database, guild, "redirect-two"); !errors.Is(err, db.ErrSnippetNotFound) {
		t.Fatalf("deleted snippet's alias still resolves: %v", err)
	}
	must(db.CreateSnippet(ctx, database, guild, "redirect-two", owner, "freed"))
	if _, err := db.ClaimSnippetByID(ctx, database, guild, current.ID, current.Revision); !errors.Is(err, db.ErrSnippetNotFound) {
		t.Fatalf("old preview resolved to a reused name: %v", err)
	}
}
