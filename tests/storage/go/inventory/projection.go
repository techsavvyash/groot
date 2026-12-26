package inventory

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/techsavvyash/groot/runtimes/go/storage"
)

const ProjectionConsumer = "inventory.projection.v1"

// Project applies one versioned snapshot without letting duplicates or delayed
// older events lower the local projection.
func Project(ctx context.Context, db *sql.DB, event storage.Event) (bool, error) {
	if event.Type != "inventory.reserved" || event.Version != 1 || !identifier.MatchString(event.Workspace) {
		return false, storage.ErrInvalidEvent
	}
	var payload EventPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil || !identifier.MatchString(payload.SKU) ||
		payload.Available < 0 || payload.Version <= 0 || payload.Units <= 0 {
		return false, storage.ErrInvalidEvent
	}
	return storage.Consume(ctx, db, ProjectionConsumer, event, func(ctx context.Context, tx *sql.Tx, _ storage.Event) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO inventory_projection(workspace,sku,available,version)
			VALUES($1,$2,$3,$4) ON CONFLICT(workspace,sku) DO UPDATE
			SET available=EXCLUDED.available,version=EXCLUDED.version,refreshed_at=statement_timestamp()
			WHERE inventory_projection.version<EXCLUDED.version`,
			event.Workspace, payload.SKU, payload.Available, payload.Version)
		return err
	})
}
