package db_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

func TestSnippetOwnershipAndLock(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	const guild, name, owner, other = "guild", "hello", "owner", "other"

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	wantError := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got error %v, want %v", err, want)
		}
	}
	edit := func(actor string, staff bool, text string) error {
		_, err := db.EditSnippet(ctx, database, guild, name, actor, staff, text)
		return err
	}
	lock := func(locked bool) error {
		_, err := db.SetSnippetLocked(ctx, database, guild, name, locked)
		return err
	}
	remove := func(actor string, staff bool) error {
		snippet, err := db.GetSnippet(ctx, database, guild, name)
		if err != nil {
			return err
		}
		return db.DeleteSnippetByID(ctx, database, guild, snippet.ID, snippet.Revision, actor, staff)
	}

	created, err := db.CreateSnippet(ctx, database, guild, name, owner, "original")
	must(err)
	if created.ID == 0 || created.Name != name || created.OwnerID != owner || created.Content != "original" || created.Locked || created.Revision != 1 {
		t.Fatalf("created snapshot = %+v", created)
	}
	_, err = db.CreateSnippet(ctx, database, guild, name, other, "replacement")
	wantError(err, db.ErrSnippetExists)
	wantError(edit(other, false, "replacement"), db.ErrSnippetNotEditable)
	wantError(remove(other, false), db.ErrSnippetNotEditable)
	must(edit(owner, false, "owner edit"))

	must(lock(true))
	wantError(edit(owner, false, "locked"), db.ErrSnippetNotEditable)
	wantError(remove(owner, false), db.ErrSnippetNotEditable)
	must(edit(other, true, "staff edit"))
	_, err = db.EditSnippet(ctx, database, "elsewhere", name, other, true, "other guild")
	wantError(err, db.ErrSnippetNotEditable)
	_, err = db.SetSnippetLocked(ctx, database, "elsewhere", name, false)
	wantError(err, db.ErrSnippetNotFound)
	got, err := db.ClaimSnippetByName(ctx, database, guild, name)
	must(err)
	if got.Content != "staff edit" {
		t.Fatalf("locked snippet content = %q, want staff edit", got.Content)
	}

	entries, err := db.ListSnippets(ctx, database, guild, db.SnippetFilter{}, 10)
	must(err)
	if want := []db.SnippetInfo{{ID: 1, Name: name, OwnerID: owner, Locked: true}}; !slices.Equal(entries, want) {
		t.Fatalf("listed %+v, want %+v", entries, want)
	}
	must(lock(false))
	must(remove(owner, false))
	_, err = db.ClaimSnippetByName(ctx, database, guild, name)
	wantError(err, db.ErrSnippetNotFound)

	_, err = db.CreateSnippet(ctx, database, guild, name, owner, "new snippet")
	must(err)
	must(lock(true))
	got, err = db.ClaimSnippetByName(ctx, database, guild, name)
	must(err)
	if got.Content != "new snippet" {
		t.Fatalf("recreated snippet content = %q, want new snippet", got.Content)
	}
	must(remove(other, true))
}

func TestSnippetConcurrentCooldown(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	const guild, otherGuild, name, text = "guild", "other-guild", "hello", "hello there"

	for _, id := range []string{guild, otherGuild} {
		if _, err := db.CreateSnippet(ctx, database, id, name, "owner", text); err != nil {
			t.Fatal(err)
		}
	}

	const callers = 12
	start := make(chan struct{})
	results := make(chan error, callers)
	for range callers {
		go func() {
			<-start
			_, err := db.ClaimSnippetByName(ctx, database, guild, name)
			results <- err
		}()
	}
	close(start)

	var successes int
	for range callers {
		err := <-results
		switch {
		case err == nil:
			successes++
		case !errors.Is(err, db.ErrSnippetOnCooldown):
			t.Errorf("claim: %v", err)
		}
	}
	if successes != 1 {
		t.Errorf("got %d successful claims, want 1", successes)
	}
	if got, err := db.ClaimSnippetByName(ctx, database, otherGuild, name); err != nil || got.Content != text {
		t.Fatalf("claim in other guild = %q, %v", got.Content, err)
	}
	if _, err := database.ExecContext(ctx, `
		UPDATE snippets SET cooldown_until = CAST(unixepoch('now', 'subsec') * 1000 AS INTEGER) - 1
		WHERE guild_id = ? AND name = ?
	`, guild, name); err != nil {
		t.Fatal(err)
	}
	if got, err := db.ClaimSnippetByName(ctx, database, guild, name); err != nil || got.Content != text {
		t.Fatalf("claim after expiry = %q, %v", got.Content, err)
	}
}

func TestListSnippetsPrefixAndCursor(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	const guild, owner = "guild", "owner"
	for _, name := range []string{"ab_other", "a_first", "a_second", "a_third"} {
		if _, err := db.CreateSnippet(ctx, database, guild, name, owner, "sample text"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.CreateSnippet(ctx, database, "elsewhere", "a_elsewhere", owner, "sample text"); err != nil {
		t.Fatal(err)
	}

	first, err := db.ListSnippets(ctx, database, guild, db.SnippetFilter{Prefix: "a_"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []db.SnippetInfo{{ID: 2, Name: "a_first", OwnerID: owner}, {ID: 3, Name: "a_second", OwnerID: owner}}
	if !slices.Equal(first, want) {
		t.Fatalf("first page = %+v, want %+v", first, want)
	}
	next, err := db.ListSnippets(ctx, database, guild, db.SnippetFilter{Prefix: "a_", After: first[1].Name}, 2)
	if err != nil {
		t.Fatal(err)
	}
	want = []db.SnippetInfo{{ID: 4, Name: "a_third", OwnerID: owner}}
	if !slices.Equal(next, want) {
		t.Fatalf("second page = %+v, want %+v", next, want)
	}

	for _, tc := range []struct {
		after string
		want  []db.SnippetInfo
	}{
		{after: "a-zzz", want: first},
		{after: "a_second-extra", want: next},
		{after: "ab", want: nil},
	} {
		got, err := db.ListSnippets(ctx, database, guild, db.SnippetFilter{Prefix: "a_", After: tc.after}, 2)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("page after %q = %+v, %v; want %+v", tc.after, got, err, tc.want)
		}
	}
}
