package core

// BaseURL is the endpoint's address as a config check sees it, and WireURL the
// one a request goes to.
func BaseURL(e LLMEndpoint) string { return e.baseURL() }

func WireURL(e LLMEndpoint) string { return e.wire().url(e) }
