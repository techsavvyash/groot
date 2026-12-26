-- The service owns its aggregate, idempotency result and audit trail.
CREATE TABLE inventory_stock (
    workspace text NOT NULL CHECK (workspace <> ''),
    sku text NOT NULL CHECK (sku <> ''),
    available integer NOT NULL CHECK (available >= 0),
    version bigint NOT NULL CHECK (version >= 0),
    PRIMARY KEY (workspace, sku)
);

CREATE TABLE inventory_receipts (
    workspace text NOT NULL CHECK (workspace <> ''),
    actor text NOT NULL CHECK (actor <> ''),
    operation text NOT NULL CHECK (operation <> ''),
    retry_key text NOT NULL CHECK (retry_key <> ''),
    intent_hash text NOT NULL CHECK (intent_hash ~ '^[a-f0-9]{64}$'),
    available integer NOT NULL CHECK (available >= 0),
    version bigint NOT NULL CHECK (version > 0),
    event_id text NOT NULL UNIQUE CHECK (event_id <> ''),
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (workspace, actor, operation, retry_key)
);

CREATE TABLE inventory_audit (
    event_id text PRIMARY KEY CHECK (event_id <> ''),
    workspace text NOT NULL CHECK (workspace <> ''),
    actor text NOT NULL CHECK (actor <> ''),
    operation text NOT NULL CHECK (operation <> ''),
    retry_key text NOT NULL CHECK (retry_key <> ''),
    sku text NOT NULL CHECK (sku <> ''),
    units integer NOT NULL CHECK (units > 0),
    version bigint NOT NULL CHECK (version > 0),
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (workspace, sku, version)
);

-- The relay transaction claims work and releases the connection before publishing.
CREATE TABLE groot_outbox (
    event_id text PRIMARY KEY CHECK (event_id <> ''),
    workspace text NOT NULL CHECK (workspace <> ''),
    event_type text NOT NULL CHECK (event_type <> ''),
    event_version integer NOT NULL CHECK (event_version > 0),
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    available_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease_token text,
    lease_until timestamptz,
    published_at timestamptz,
    quarantined_at timestamptz,
    failure_code text,
    CHECK ((lease_token IS NULL) = (lease_until IS NULL)),
    CHECK (published_at IS NULL OR quarantined_at IS NULL),
    CHECK (lease_token IS NULL OR (published_at IS NULL AND quarantined_at IS NULL))
);
CREATE INDEX groot_outbox_pending ON groot_outbox (available_at, created_at, event_id)
    WHERE published_at IS NULL AND quarantined_at IS NULL;

CREATE TABLE groot_inbox (
    consumer text NOT NULL CHECK (consumer <> ''),
    event_id text NOT NULL CHECK (event_id <> ''),
    received_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (consumer, event_id)
);

-- A monotonically versioned local view. Ignore late snapshots when applying an event.
CREATE TABLE inventory_projection (
    workspace text NOT NULL,
    sku text NOT NULL,
    available integer NOT NULL CHECK (available >= 0),
    version bigint NOT NULL CHECK (version >= 0),
    refreshed_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (workspace, sku)
);

CREATE TABLE groot_replay_audit (
    replay_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id text NOT NULL,
    actor text NOT NULL CHECK (actor <> ''),
    reason text NOT NULL CHECK (reason <> ''),
    previous_attempts integer NOT NULL,
    replayed_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
