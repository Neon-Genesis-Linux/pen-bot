CREATE TABLE IF NOT EXISTS snippets (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    guild_id TEXT NOT NULL CHECK (guild_id <> ''),
    name TEXT NOT NULL CHECK (
        length(name) BETWEEN 1 AND 32 AND name NOT GLOB '*[^a-z0-9_-]*' AND instr(name, char(0)) = 0
    ),
    owner_id TEXT NOT NULL CHECK (owner_id <> ''),
    content TEXT NOT NULL CHECK (length(content) BETWEEN 1 AND 1000 AND instr(content, char(0)) = 0),
    locked INTEGER NOT NULL DEFAULT 0 CHECK (locked IN (0, 1)),
    cooldown_until DATETIME,
    UNIQUE (guild_id, name)
);
