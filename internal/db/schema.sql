CREATE TABLE IF NOT EXISTS rooms (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT    NOT NULL UNIQUE,
    description TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
);

-- key is the lowercased name. There are no accounts: the name is the identity.
-- Room messages up to joined_id existed before the person did, so they never
-- count as unread.
CREATE TABLE IF NOT EXISTS users (
    key       TEXT    PRIMARY KEY,
    name      TEXT    NOT NULL,
    color     INTEGER NOT NULL DEFAULT 0,
    joined_id INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;

-- conv is "room:<name>" or "dm:<key>:<key>" with sorted keys. to_key is empty
-- in rooms. search is the lowercased text and file name. cid comes from the
-- client, so a message that is sent again after a lost connection is stored
-- once. AUTOINCREMENT, because clients page by id and remember what they read.
-- kind is empty for what people write, and 'system' for a notice of the server.
CREATE TABLE IF NOT EXISTS messages (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    conv       TEXT    NOT NULL,
    from_key   TEXT    NOT NULL,
    from_name  TEXT    NOT NULL,
    to_key     TEXT    NOT NULL DEFAULT '',
    text       TEXT    NOT NULL,
    search     TEXT    NOT NULL,
    cid        TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    kind       TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS messages_conv ON messages (conv, id);
CREATE INDEX IF NOT EXISTS messages_dm_from ON messages (from_key) WHERE to_key <> '';
CREATE INDEX IF NOT EXISTS messages_dm_to ON messages (to_key) WHERE to_key <> '';
CREATE UNIQUE INDEX IF NOT EXISTS messages_cid ON messages (from_key, cid) WHERE cid <> '';

CREATE TABLE IF NOT EXISTS reactions (
    message_id INTEGER NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    emoji      TEXT    NOT NULL,
    user_key   TEXT    NOT NULL,
    user_name  TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (message_id, emoji, user_key)
) WITHOUT ROWID;

-- message_id is NULL until the message with the file is sent.
CREATE TABLE IF NOT EXISTS uploads (
    id         TEXT    PRIMARY KEY,
    file       TEXT    NOT NULL UNIQUE,
    name       TEXT    NOT NULL,
    size       INTEGER NOT NULL,
    mime       TEXT    NOT NULL,
    kind       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    message_id INTEGER UNIQUE REFERENCES messages (id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS reads (
    user_key TEXT    NOT NULL,
    conv     TEXT    NOT NULL,
    last_id  INTEGER NOT NULL,
    PRIMARY KEY (user_key, conv)
) WITHOUT ROWID;
