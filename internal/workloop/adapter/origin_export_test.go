package adapter

// WithOriginEndpoint redirects the GraphQL API to an httptest.Server.
func WithOriginEndpoint(endpoint string) OriginOption {
	return func(o *Origin) { o.endpoint = endpoint }
}

// WithOriginAPI redirects the REST API main's runs are read from to an
// httptest.Server.
func WithOriginAPI(base string) OriginOption {
	return func(o *Origin) { o.api = base }
}
