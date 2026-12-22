package llm

import (
	"net/http"
	"time"
)

// Other targets retain the default transport, including the iPhone/iSH build.
var providerTransport http.RoundTripper

func newProviderHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: providerTransport}
}
