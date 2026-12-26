// Package v2 exposes the public IR 2.0 schema for validation by the compiler.
package v2

import _ "embed"

//go:embed application.schema.json
var ApplicationSchema []byte
