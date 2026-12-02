package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// SnippetMetadataLimit bounds the aliases and tags displayed on one snippet.
const SnippetMetadataLimit = 10

var (
	// ErrSnippetChanged indicates the snippet or its tag assignments changed
	// after they were previewed.
	ErrSnippetChanged = errors.New("snippet changed since preview")
	// ErrSnippetMetadataLimit indicates the snippet cannot accept another alias or tag.
	ErrSnippetMetadataLimit = errors.New("snippet metadata limit reached")
	// ErrSnippetTagNotFound indicates the tag has not been created in this guild.
	ErrSnippetTagNotFound = errors.New("snippet tag not found")
	// ErrSnippetAliasNotFound indicates the alias does not point to this snippet.
	ErrSnippetAliasNotFound = errors.New("alias does not point to this snippet")
)

// SnippetNameConflict reports which canonical snippet already owns the requested name.
type SnippetNameConflict struct {
	Name      string
	Canonical string
}

func (e *SnippetNameConflict) Error() string {
	return fmt.Sprintf("%q already points to %q", e.Name, e.Canonical)
}

// Snippet contains the canonical content and the metadata displayed with it.
type Snippet struct {
	ID int64
	// Revision changes with the displayed record, independent of its cooldown.
	Revision int64
	Name     string
	OwnerID  string
	Locked   bool
	Content  string
	Aliases  []string
	Tags     []string
}

// snippetByName resolves a name or alias to its canonical ID.
const snippetByName = `COALESCE(
	(SELECT id FROM snippets WHERE guild_id = ?1 AND name = ?2),
	(SELECT snippet_id FROM snippet_aliases WHERE guild_id = ?1 AND name = ?2)
)`

const snippetRecord = `
	SELECT id, revision, name, owner_id, locked, content,
		(SELECT json_group_array(name ORDER BY name) FROM snippet_aliases WHERE guild_id = s.guild_id AND snippet_id = s.id),
		(SELECT json_group_array(tag ORDER BY tag) FROM snippet_tag_assignments WHERE guild_id = s.guild_id AND snippet_id = s.id)
	FROM snippets AS s WHERE guild_id = ?1 AND id = `

func scanSnippet(row *sql.Row) (Snippet, error) {
	var snippet Snippet
	var aliases, tags []byte
	err := row.Scan(&snippet.ID, &snippet.Revision, &snippet.Name, &snippet.OwnerID, &snippet.Locked, &snippet.Content, &aliases, &tags)
	if errors.Is(err, sql.ErrNoRows) {
		return Snippet{}, ErrSnippetNotFound
	}
	if err != nil {
		return Snippet{}, err
	}
	if err := json.Unmarshal(aliases, &snippet.Aliases); err != nil {
		return Snippet{}, err
	}
	return snippet, json.Unmarshal(tags, &snippet.Tags)
}

// GetSnippet resolves a name or alias without claiming its cooldown.
func GetSnippet(ctx context.Context, database *DB, guildID, name string) (Snippet, error) {
	return scanSnippet(database.QueryRowContext(ctx, snippetRecord+snippetByName, guildID, name))
}

// GetSnippetByID reads a snippet without resolving a name that could have been reused.
func GetSnippetByID(ctx context.Context, database *DB, guildID string, id int64) (Snippet, error) {
	return scanSnippet(database.QueryRowContext(ctx, snippetRecord+`?2`, guildID, id))
}

// SnippetMetadataAction identifies a change to a snippet's aliases or tags.
type SnippetMetadataAction int

const (
	// AddSnippetAlias adds a direct alias for the canonical snippet.
	AddSnippetAlias SnippetMetadataAction = iota
	// RemoveSnippetAlias frees an alias without deleting its snippet.
	RemoveSnippetAlias
	// AttachSnippetTag assigns a guild tag to the snippet.
	AttachSnippetTag
	// DetachSnippetTag removes the assignment without deleting the tag.
	DetachSnippetTag
)

// ChangeSnippetMetadata changes an alias or assignment if the member may edit
// the snippet. It returns the updated canonical snapshot and whether it changed.
// Pass staff only after verifying guild permissions.
func ChangeSnippetMetadata(ctx context.Context, database *DB, guildID, target, actorID, value string, staff bool, action SnippetMetadataAction) (Snippet, bool, error) {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return Snippet{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	snippet, err := scanSnippet(tx.QueryRowContext(ctx, snippetRecord+snippetByName, guildID, target))
	if errors.Is(err, ErrSnippetNotFound) || (err == nil && !staff && (snippet.Locked || snippet.OwnerID != actorID)) {
		return Snippet{}, false, ErrSnippetNotEditable
	}
	if err != nil {
		return Snippet{}, false, err
	}
	changed, err := changeSnippetMetadata(ctx, tx, guildID, snippet, value, action)
	if err != nil {
		return Snippet{}, false, err
	}
	if changed {
		// Deleting an assignment increments the revision via the trigger, including
		// when the deletion is cascaded from a removed tag.
		if action != DetachSnippetTag {
			if _, err := tx.ExecContext(ctx, `UPDATE snippets SET revision = revision + 1 WHERE guild_id = ? AND id = ?`, guildID, snippet.ID); err != nil {
				return Snippet{}, false, err
			}
		}
		snippet, err = scanSnippet(tx.QueryRowContext(ctx, snippetRecord+`?2`, guildID, snippet.ID))
		if err != nil {
			return Snippet{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Snippet{}, false, err
	}
	return snippet, changed, nil
}

func changeSnippetMetadata(ctx context.Context, tx *sql.Tx, guildID string, snippet Snippet, value string, action SnippetMetadataAction) (bool, error) {
	var result sql.Result
	var err error
	switch action {
	case AddSnippetAlias:
		canonical, err := scanSnippet(tx.QueryRowContext(ctx, snippetRecord+snippetByName, guildID, value))
		if err == nil {
			if canonical.ID == snippet.ID && value != canonical.Name {
				return false, nil
			}
			return false, &SnippetNameConflict{Name: value, Canonical: canonical.Name}
		}
		if !errors.Is(err, ErrSnippetNotFound) {
			return false, err
		}
		if len(snippet.Aliases) >= SnippetMetadataLimit {
			return false, ErrSnippetMetadataLimit
		}
		result, err = tx.ExecContext(ctx, `INSERT INTO snippet_aliases (guild_id, snippet_id, name) VALUES (?, ?, ?)`, guildID, snippet.ID, value)
		if err != nil {
			return false, err
		}
		count, err := result.RowsAffected()
		return count > 0, err
	case RemoveSnippetAlias:
		result, err = tx.ExecContext(ctx, `DELETE FROM snippet_aliases WHERE guild_id = ? AND snippet_id = ? AND name = ?`, guildID, snippet.ID, value)
	case AttachSnippetTag:
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM snippet_tags WHERE guild_id = ? AND name = ?)`, guildID, value).Scan(&exists); err != nil {
			return false, err
		}
		if !exists {
			return false, ErrSnippetTagNotFound
		}
		if len(snippet.Tags) >= SnippetMetadataLimit {
			for _, tag := range snippet.Tags {
				if tag == value {
					return false, nil
				}
			}
			return false, ErrSnippetMetadataLimit
		}
		result, err = tx.ExecContext(ctx, `INSERT INTO snippet_tag_assignments (guild_id, snippet_id, tag) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, guildID, snippet.ID, value)
	case DetachSnippetTag:
		result, err = tx.ExecContext(ctx, `DELETE FROM snippet_tag_assignments WHERE guild_id = ? AND snippet_id = ? AND tag = ?`, guildID, snippet.ID, value)
	default:
		return false, fmt.Errorf("unknown snippet metadata action %d", action)
	}
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 && action == RemoveSnippetAlias {
		return false, ErrSnippetAliasNotFound
	}
	return count > 0, err
}

// CreateSnippetTag creates a reusable guild tag, reporting false if it already exists.
func CreateSnippetTag(ctx context.Context, database *DB, guildID, tag string) (bool, error) {
	result, err := database.ExecContext(ctx, `INSERT INTO snippet_tags (guild_id, name) VALUES (?, ?) ON CONFLICT DO NOTHING`, guildID, tag)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

// DeleteSnippetTag removes the confirmed tag and assignments if the usage
// count still matches. The caller must verify guild staff permissions.
func DeleteSnippetTag(ctx context.Context, database *DB, guildID string, id, count int64) error {
	return writeSnippet(ctx, database, ErrSnippetChanged, `
		DELETE FROM snippet_tags WHERE guild_id = ? AND id = ? AND
			(SELECT count(*) FROM snippet_tag_assignments a WHERE a.guild_id = snippet_tags.guild_id AND a.tag = snippet_tags.name) = ?
	`, guildID, id, count)
}

// GetSnippetTagUsage reports a tag's stable ID and current usage in this guild.
func GetSnippetTagUsage(ctx context.Context, database *DB, guildID, tag string) (int64, int64, error) {
	var id, count int64
	err := database.QueryRowContext(ctx, `SELECT id, (SELECT count(*) FROM snippet_tag_assignments WHERE guild_id = ?1 AND tag = ?2)
		FROM snippet_tags WHERE guild_id = ?1 AND name = ?2`, guildID, tag).Scan(&id, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrSnippetTagNotFound
	}
	return id, count, err
}

// ListSnippetTags returns the guild tags matching a normalized prefix. limit
// must be positive.
func ListSnippetTags(ctx context.Context, database *DB, guildID, prefix string, limit int) ([]string, error) {
	rows, err := database.QueryContext(ctx, `SELECT name FROM snippet_tags WHERE guild_id = ? AND name >= ? AND name < ? ORDER BY name LIMIT ?`,
		guildID, prefix, prefix+"{", limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var tags []string
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err != nil {
			return nil, err
		}
		tags = append(tags, tag)
	}
	return tags, rows.Err()
}
