-- One Campfire installation has one account. A fixed primary key arbitrates
-- simultaneous setup attempts, including requests handled by different servers.
CREATE TABLE accounts (
    id bigint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    name text NOT NULL,
    join_code text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL CHECK (btrim(name) <> ''),
    email_address text NOT NULL UNIQUE,
    password_digest text NOT NULL,
    role text NOT NULL DEFAULT 'member' CHECK (role IN ('member','administrator','bot')),
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','deactivated','banned')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE avatars (
    user_id bigint PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    data bytea NOT NULL
);

CREATE TABLE rooms (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    creator_id bigint NOT NULL REFERENCES users,
    name text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('open','closed','direct')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE memberships (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    room_id bigint NOT NULL REFERENCES rooms ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    involvement text NOT NULL DEFAULT 'mentions' CHECK (involvement IN ('invisible','nothing','mentions','everything')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (room_id,user_id)
);
CREATE INDEX memberships_by_user ON memberships(user_id,room_id);

CREATE TABLE sessions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    token_digest text NOT NULL UNIQUE,
    user_agent text NOT NULL,
    ip_address text NOT NULL,
    last_active_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_by_user ON sessions(user_id);

---- create above / drop below ----

DROP TABLE sessions, memberships, rooms, avatars, users, accounts;
