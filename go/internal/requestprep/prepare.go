// Package requestprep contains only host-authorized outbound request preparation.
package requestprep

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

type Validator interface{ ValidateEndpoint(string) error }
type Headers interface {
	Headers(context.Context) (http.Header, error)
}

// Prepare authorizes the canonical endpoint before requesting per-call credentials.
// Authentication and redirect decisions remain in the protocol adapter and host.
func Prepare(ctx context.Context, raw string, validator Validator, source Headers, invalid error) (string, http.Header, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || validator == nil {
		return "", nil, invalid
	}
	endpoint := u.String()
	if validator.ValidateEndpoint(endpoint) != nil {
		return "", nil, invalid
	}
	headers := make(http.Header)
	if source != nil {
		provided, err := source.Headers(ctx)
		if err != nil {
			return "", nil, err
		}
		headers = provided.Clone()
	}
	return endpoint, headers, nil
}
