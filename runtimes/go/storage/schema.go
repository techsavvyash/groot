package storage

import _ "embed"

//go:embed postgres.sql
var postgresSchema string

// PostgresSchema returns the SQL migration for the PostgreSQL outbox, inbox,
// and operator audit tables. Apply it through the service's migration runner.
func PostgresSchema() string { return postgresSchema }
