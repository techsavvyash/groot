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

-- A monotonically versioned local view. Ignore late snapshots when applying an event.
CREATE TABLE inventory_projection (
    workspace text NOT NULL,
    sku text NOT NULL,
    available integer NOT NULL CHECK (available >= 0),
    version bigint NOT NULL CHECK (version >= 0),
    refreshed_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (workspace, sku)
);
