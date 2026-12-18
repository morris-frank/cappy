package runstore

// The schema mapper, for the fixture round trips in mapping_test.go.
var (
	ToEnvelope   = toEnvelope
	FromEnvelope = fromEnvelope
)

// SchemaVersion is the run-envelope version this store writes.
const SchemaVersion = schemaVersion
