package a2a

import (
	"context"
	"errors"
	"net/http"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/requestprep"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
)

// The A2A shadow is an explicit delegated Agent-compatible child, not a
// generic Kernel Run. Share the exact accepted kind with Handoff verification.
const RunKind = handoff.RemoteAgentRunKind

var ErrInvalidTransport = errors.New("invalid A2A transport")

// EndpointValidator applies host-owned outbound network policy before A2A requests.
type EndpointValidator interface {
	ValidateEndpoint(string) error
}

// EndpointValidatorFunc adapts a host validation function.
type EndpointValidatorFunc func(string) error

func (validator EndpointValidatorFunc) ValidateEndpoint(endpoint string) error {
	return validator(endpoint)
}

// HeaderProvider supplies request-scoped authentication or routing metadata.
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

// Transport is the network seam used by the A2A wire adapter.
type Transport struct {
	client    *http.Client
	validator EndpointValidator
	headers   HeaderProvider
}

// NewTransport refuses implicit network defaults so security/tracing stay host-owned.
// Protocol clients copy the HTTP client and reject all redirects while preserving
// host rejections. Hosts must configure final discovery and interface URLs.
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

// RemoteAgentDescriptor is the immutable host-neutral discovery projection used
// by composition before a concrete A2A client is created.
type RemoteAgentDescriptor struct {
	Name            string
	Description     string
	AgentVersion    string
	PreferredURL    string
	ProtocolVersion string
	ProtocolBinding string
	Tenant          string
	Capabilities    []string
}

// CloneRemoteAgentDescriptor isolates discovered capability slices from cache mutation.
func CloneRemoteAgentDescriptor(descriptor RemoteAgentDescriptor) RemoteAgentDescriptor {
	descriptor.Capabilities = append([]string(nil), descriptor.Capabilities...)
	return descriptor
}
