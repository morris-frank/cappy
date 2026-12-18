// Package schemas makes the contracts in this directory readable by a running
// binary. It declares no contract of its own: the JSON files beside this one
// are the contracts, human-edited, and `go generate ./...` reads them from disk
// to produce internal/gen/contract.
//
// It exists because one artifact cappy serves has to carry a schema rather than
// be generated from it — the HTTP surface's OpenAPI document describes every
// route's response body as schemas/console-result.schema.json, and a document
// that named the file instead of holding it would describe a shape no client
// could fetch. A `//go:embed` cannot reach out of its own package directory, so
// the alternative to this file is a copy of the schema somewhere under
// internal/, which is the second place this repository refuses to keep a fact
// in.
package schemas

import _ "embed"

// ConsoleResult is schemas/console-result.schema.json, verbatim. The bytes are
// the file's, so a schema change reaches every consumer at once and none of
// them can be out of date with it.
//
//go:embed console-result.schema.json
var ConsoleResult []byte
