package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	// SnippetNameLimit is the maximum number of characters in a snippet name.
	SnippetNameLimit = 32
	// SnippetContentLimit is the maximum number of characters in snippet text.
	SnippetContentLimit = 1000
	// SnippetCooldown is the minimum time between claims of the same snippet.
	SnippetCooldown = 10 * time.Second
)

var (
	// ErrSnippetExists means the guild already has a snippet with that name.
	ErrSnippetExists = errors.New("snippet already exists")
	// ErrSnippetNotEditable means the snippet is missing or the actor cannot edit it.
	ErrSnippetNotEditable = errors.New("snippet is missing or cannot be edited")
	// ErrSnippetNotFound means the guild has no snippet with that name.
	ErrSnippetNotFound = errors.New("snippet not found")
	// ErrSnippetOnCooldown means the snippet was recently claimed for posting.
	ErrSnippetOnCooldown = errors.New("snippet is on cooldown")
)

// SnippetInfo describes a snippet in a guild's directory.
type SnippetInfo struct {
	ID      int64
	Name    string
	OwnerID string
	Locked  bool
	// MatchingAlias is set when only an alias matched the search prefix.
	MatchingAlias string
}

// SnippetFilter narrows the snippet directory. Prefix, After, Before and Tag
// take normalized names, OwnerID a user ID string, and a nil Locked leaves the
// lock filter unset. Empty strings leave their filter unset.
type SnippetFilter struct {
	Prefix  string
	After   string
	Before  string
	OwnerID string
	Locked  *bool
	Tag     string
}

// CreateSnippet saves text under a fresh name and returns the inserted record.
// name must already be normalized and valid, and content must satisfy
// [SnippetContentLimit]; invalid values surface as database constraint errors.
// A taken canonical name returns ErrSnippetExists; a taken alias returns a
// [SnippetNameConflict].
func CreateSnippet(ctx context.Context, database *DB, guildID, name, ownerID, content string) (Snippet, error) {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return Snippet{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var canonical string
	err = tx.QueryRowContext(ctx, `SELECT s.name FROM snippet_aliases a JOIN snippets s ON s.id = a.snippet_id
		WHERE a.guild_id = ? AND a.name = ?`, guildID, name).Scan(&canonical)
	if err == nil {
		return Snippet{}, &SnippetNameConflict{Name: name, Canonical: canonical}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Snippet{}, err
	}
	return commitSnippetSnapshot(ctx, tx, guildID, ErrSnippetExists, `
		INSERT INTO snippets (guild_id, name, owner_id, content)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (guild_id, name) DO NOTHING
		RETURNING id
	`, guildID, name, ownerID, content)
}

// EditSnippet replaces the text and returns the saved snippet. It returns
// ErrSnippetNotEditable if the target is missing or the actor is neither
// staff nor the owner of an unlocked snippet. Pass staff only after
// verifying guild permissions.
func EditSnippet(ctx context.Context, database *DB, guildID, name, actorID string, staff bool, content string) (Snippet, error) {
	return writeSnippetSnapshot(ctx, database, guildID, ErrSnippetNotEditable, `
		UPDATE snippets SET content = ?3, revision = revision + 1
		WHERE guild_id = ?1 AND id = `+snippetByName+` AND (?4 OR (owner_id = ?5 AND locked = 0))
		RETURNING id
	`, guildID, name, content, staff, actorID)
}

// EditSnippetByID applies the same permission checks as [EditSnippet].
// A stale revision also returns ErrSnippetNotEditable.
func EditSnippetByID(ctx context.Context, database *DB, guildID string, id, revision int64, actorID string, staff bool, content string) (Snippet, error) {
	return writeSnippetSnapshot(ctx, database, guildID, ErrSnippetNotEditable, `
		UPDATE snippets SET content = ?, revision = revision + 1
		WHERE guild_id = ? AND id = ? AND revision = ? AND (? OR (owner_id = ? AND locked = 0))
		RETURNING id
	`, content, guildID, id, revision, staff, actorID)
}

// DeleteSnippetByID deletes the confirmed revision under the same permission
// and error rules as [EditSnippetByID].
func DeleteSnippetByID(ctx context.Context, database *DB, guildID string, id, revision int64, actorID string, staff bool) error {
	return writeSnippet(ctx, database, ErrSnippetNotEditable, `
		DELETE FROM snippets WHERE guild_id = ? AND id = ? AND revision = ?
			AND (? OR (owner_id = ? AND locked = 0))
	`, guildID, id, revision, staff, actorID)
}

// SetSnippetLocked returns the snippet after setting its lock. The caller
// must verify staff permissions before calling it.
func SetSnippetLocked(ctx context.Context, database *DB, guildID, name string, locked bool) (Snippet, error) {
	return writeSnippetSnapshot(ctx, database, guildID, ErrSnippetNotFound, `
		UPDATE snippets SET locked = ?3, revision = revision + (locked <> ?3)
		WHERE guild_id = ?1 AND id = `+snippetByName+` RETURNING id`,
		guildID, name, locked)
}

func writeSnippetSnapshot(ctx context.Context, database *DB, guildID string, noMatch error, query string, args ...any) (Snippet, error) {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return Snippet{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return commitSnippetSnapshot(ctx, tx, guildID, noMatch, query, args...)
}

func commitSnippetSnapshot(ctx context.Context, tx *sql.Tx, guildID string, noMatch error, query string, args ...any) (Snippet, error) {
	var id int64
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&id); errors.Is(err, sql.ErrNoRows) {
		return Snippet{}, noMatch
	} else if err != nil {
		return Snippet{}, err
	}
	// Read by ID in the same transaction; a name can be freed or reused later.
	snippet, err := scanSnippet(tx.QueryRowContext(ctx, snippetRecord+`?2`, guildID, id))
	if err != nil {
		return Snippet{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snippet{}, err
	}
	return snippet, nil
}

func writeSnippet(ctx context.Context, database *DB, noMatch error, query string, args ...any) error {
	result, err := database.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return noMatch
	}
	return err
}

// ClaimSnippetByName atomically claims the canonical snippet for a post.
// Its cooldown belongs to the stored snippet and ends when it is deleted.
func ClaimSnippetByName(ctx context.Context, database *DB, guildID, name string) (Snippet, error) {
	return claimSnippet(ctx, database, guildID, name, snippetByName, 0)
}

// ClaimSnippetByID atomically claims a snippet for posting. If its revision
// changed since preview, it returns the current record and ErrSnippetChanged
// without starting the cooldown. revision must be positive.
func ClaimSnippetByID(ctx context.Context, database *DB, guildID string, id, revision int64) (Snippet, error) {
	if revision <= 0 {
		return Snippet{}, ErrSnippetChanged
	}
	return claimSnippet(ctx, database, guildID, id, `?2`, revision)
}

func claimSnippet(ctx context.Context, database *DB, guildID string, target any, selector string, revision int64) (Snippet, error) {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return Snippet{}, err
	}
	defer func() { _ = tx.Rollback() }()

	// Use SQLite's clock so waiting for a write lock cannot shorten the cooldown.
	const nowMillis = "CAST(unixepoch('now', 'subsec') * 1000 AS INTEGER)"
	snippet, err := scanSnippet(tx.QueryRowContext(ctx, snippetRecord+selector, guildID, target))
	if err != nil {
		return Snippet{}, err
	}
	if revision != 0 && snippet.Revision != revision {
		return snippet, ErrSnippetChanged
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE snippets SET cooldown_until = `+nowMillis+` + ?
		WHERE guild_id = ? AND id = ?
			AND (cooldown_until IS NULL OR cooldown_until <= `+nowMillis+`)
	`, SnippetCooldown.Milliseconds(), guildID, snippet.ID)
	if err != nil {
		return Snippet{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return Snippet{}, err
	}
	if count == 0 {
		return Snippet{}, ErrSnippetOnCooldown
	}
	if err := tx.Commit(); err != nil {
		return Snippet{}, err
	}
	return snippet, nil
}

// ListSnippets returns up to limit matching entries in name order, descending
// when Before is set. After and Before are exclusive bounds, and limit must be
// positive.
func ListSnippets(ctx context.Context, database *DB, guildID string, filter SnippetFilter, limit int) ([]SnippetInfo, error) {
	// '{' sorts after every allowed name byte. Literal index ranges preserve
	// underscores and let canonical-name matches seek from the page cursor.
	upper := "{"
	order := `ORDER BY name ASC LIMIT ?`
	if filter.Before != "" {
		upper = min(upper, filter.Before)
		order = `ORDER BY name DESC LIMIT ?`
	}
	const filters = `
		WHERE guild_id = ?1 AND name > ?2 AND name < ?3
			AND (?4 = '' OR owner_id = ?4) AND (?5 IS NULL OR locked = ?5)
			AND (?6 = '' OR EXISTS (SELECT 1 FROM snippet_tag_assignments WHERE guild_id = ?1 AND snippet_id = s.id AND tag = ?6))
	`
	query := `SELECT id, name, owner_id, locked, '' AS matching_alias FROM snippets AS s ` + filters
	args := []any{guildID, filter.After, upper, filter.OwnerID, filter.Locked, filter.Tag}
	if filter.Prefix != "" {
		// Aliases can point outside the canonical prefix range. Search their own
		// index and skip canonical matches so several aliases never duplicate a result.
		query += `AND name >= ?7 AND name < ?8
			UNION ALL
			SELECT s.id, s.name, s.owner_id, s.locked, a.matching_alias
			FROM snippets AS s JOIN (
				SELECT snippet_id, min(name) AS matching_alias FROM snippet_aliases
				WHERE guild_id = ?1 AND name >= ?7 AND name < ?8
				GROUP BY snippet_id
			) AS a ON a.snippet_id = s.id ` + filters + `AND NOT (name >= ?7 AND name < ?8) `
		args = append(args, filter.Prefix, filter.Prefix+"{")
	}
	rows, err := database.QueryContext(ctx, query+order, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var snippets []SnippetInfo
	for rows.Next() {
		var snippet SnippetInfo
		if err := rows.Scan(&snippet.ID, &snippet.Name, &snippet.OwnerID, &snippet.Locked, &snippet.MatchingAlias); err != nil {
			return nil, err
		}
		snippets = append(snippets, snippet)
	}
	return snippets, rows.Err()
}
