// Package v1 embeds the public local-observation schema.
package v1

import _ "embed"

//go:embed live.schema.json
var LiveSchema []byte
