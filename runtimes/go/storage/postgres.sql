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

CREATE TABLE groot_replay_audit (
    replay_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id text NOT NULL,
    actor text NOT NULL CHECK (actor <> ''),
    reason text NOT NULL CHECK (reason <> ''),
    previous_attempts integer NOT NULL,
    replayed_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE groot_reconciliation_audit (
    reconciliation_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id text NOT NULL,
    actor text NOT NULL CHECK (actor <> ''),
    reason text NOT NULL CHECK (reason <> ''),
    decision text NOT NULL CHECK (decision IN ('confirmed-applied', 'confirmed-not-applied')),
    decided_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX groot_reconciliation_confirmed ON groot_reconciliation_audit (event_id)
    WHERE decision = 'confirmed-applied';
