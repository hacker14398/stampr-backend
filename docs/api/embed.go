// Package api embeds the OpenAPI contract (openapi.yaml, the source of truth
// for the HTTP API) so the server can publish it at GET /openapi.yaml for the
// app team's contract test.
package api

import _ "embed"

// OpenAPI is the raw docs/api/openapi.yaml, fixed at build time.
//
//go:embed openapi.yaml
var OpenAPI []byte
