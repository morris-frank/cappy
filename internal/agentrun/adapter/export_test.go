package adapter

// WithMetadataURL points at something other than the real metadata server.
func WithMetadataURL(raw string) SliceOption {
	return func(s *SliceClient) { s.metadata = raw }
}

// The schema mappers, for the fixture round trips in mapping_test.go.
var (
	ToSavedTask   = toSavedTask
	FromSavedTask = fromSavedTask
	ToQuestion    = toQuestion
	FromQuestion  = fromQuestion
	ToAnswer      = toAnswer
	ToDismissal   = toDismissal
)

// KeychainItem is the item SecurityKeychain reads and writes service under.
var KeychainItem = SecurityKeychain{}.item
