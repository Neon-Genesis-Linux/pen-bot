ALTER TABLE snippets ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
CREATE UNIQUE INDEX snippets_guild_id_id ON snippets (guild_id, id);

CREATE TABLE snippet_aliases (
    guild_id TEXT NOT NULL,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 32 AND name NOT GLOB '*[^a-z0-9_-]*' AND instr(name, char(0)) = 0),
    snippet_id INTEGER NOT NULL,
    PRIMARY KEY (guild_id, name),
    FOREIGN KEY (guild_id, snippet_id) REFERENCES snippets (guild_id, id) ON DELETE CASCADE
);
CREATE INDEX snippet_aliases_target ON snippet_aliases (guild_id, snippet_id, name);

CREATE TABLE snippet_tags (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    guild_id TEXT NOT NULL,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 32 AND name NOT GLOB '*[^a-z0-9_-]*' AND instr(name, char(0)) = 0),
    UNIQUE (guild_id, name)
);
CREATE TABLE snippet_tag_assignments (
    guild_id TEXT NOT NULL,
    snippet_id INTEGER NOT NULL,
    tag TEXT NOT NULL,
    PRIMARY KEY (guild_id, snippet_id, tag),
    FOREIGN KEY (guild_id, snippet_id) REFERENCES snippets (guild_id, id) ON DELETE CASCADE,
    FOREIGN KEY (guild_id, tag) REFERENCES snippet_tags (guild_id, name) ON DELETE CASCADE
);
CREATE INDEX snippet_tag_assignments_tag ON snippet_tag_assignments (guild_id, tag, snippet_id);

-- Keep snippet names and aliases exclusive on insert. There is no rename API.
CREATE TRIGGER snippet_name_not_alias BEFORE INSERT ON snippets
WHEN EXISTS (SELECT 1 FROM snippet_aliases WHERE guild_id = NEW.guild_id AND name = NEW.name)
BEGIN
    SELECT RAISE(ABORT, 'snippet name is in use by an alias');
END;

CREATE TRIGGER snippet_tag_revision AFTER DELETE ON snippet_tag_assignments
BEGIN
    UPDATE snippets SET revision = revision + 1 WHERE guild_id = OLD.guild_id AND id = OLD.snippet_id;
END;
CREATE TRIGGER snippet_alias_not_name BEFORE INSERT ON snippet_aliases
WHEN EXISTS (SELECT 1 FROM snippets WHERE guild_id = NEW.guild_id AND name = NEW.name)
BEGIN
    SELECT RAISE(ABORT, 'snippet alias is in use by a name');
END;
