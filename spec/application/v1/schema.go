// Package v1 provides the versioned application-generation schema.
package v1

import _ "embed"

//go:embed application.schema.json
var Schema []byte
