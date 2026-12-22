package mcp

import (
	"context"
	"errors"
	"net/http"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/requestprep"
)

var ErrInvalidTransport = errors.New("invalid MCP transport")

// EndpointValidator applies host-owned outbound network policy before the MCP
// edge creates any request. SSRF policy deliberately remains outside this module.
type EndpointValidator interface {
	ValidateEndpoint(string) error
}

// EndpointValidatorFunc adapts a host validation function.
type EndpointValidatorFunc func(string) error

func (validator EndpointValidatorFunc) ValidateEndpoint(endpoint string) error {
	return validator(endpoint)
}

// HeaderProvider supplies request-scoped authentication or routing metadata.
// Returned headers are cloned before use so host and protocol code do not share mutation.
type HeaderProvider interface {
	Headers(context.Context) (http.Header, error)
}

// HeaderProviderFunc adapts a request-scoped header function.
type HeaderProviderFunc func(context.Context) (http.Header, error)

func (provider HeaderProviderFunc) Headers(ctx context.Context) (http.Header, error) {
	return provider(ctx)
}

// TransportDependencies are explicit host-owned network dependencies.
type TransportDependencies struct {
	HTTPClient        *http.Client
	EndpointValidator EndpointValidator
	Headers           HeaderProvider
}

// Transport is the network seam used by the MCP wire adapter.
type Transport struct {
	client    *http.Client
	validator EndpointValidator
	headers   HeaderProvider
}

// NewTransport refuses implicit network defaults so the host must supply its
// security/tracing-aware HTTP stack and endpoint policy. Protocol clients copy
// this HTTP client and reject all redirects while preserving host rejections.
func NewTransport(dependencies TransportDependencies) (*Transport, error) {
	if dependencies.HTTPClient == nil || dependencies.EndpointValidator == nil {
		return nil, ErrInvalidTransport
	}
	return &Transport{
		client: dependencies.HTTPClient, validator: dependencies.EndpointValidator, headers: dependencies.Headers,
	}, nil
}

func (transport *Transport) prepare(ctx context.Context, rawEndpoint string) (string, http.Header, error) {
	if transport == nil || transport.client == nil || transport.validator == nil {
		return "", nil, ErrInvalidTransport
	}
	return requestprep.Prepare(ctx, rawEndpoint, transport.validator, transport.headers, ErrInvalidTransport)
}
