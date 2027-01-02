package transport

import (
	"context"
	"errors"
	"maps"
	"strings"
)

var (
	// ErrUnsupportedAdapter 表示协议没有可用适配器实现。
	ErrUnsupportedAdapter = errors.New("unsupported llm adapter")
	// ErrUnsupportedStream 表示协议存在但不支持真实流式输出。
	ErrUnsupportedStream = errors.New("unsupported llm stream")
	// ErrUnsupportedImageMask 表示输入含有该媒体协议无法表达的编辑掩码。
	ErrUnsupportedImageMask = errors.New("image edit mask is incompatible with this adapter")
)

type transportAdapter interface {
	Name() string
	Generate(ctx context.Context, route RouteConfig, input GenerateInput) (*GenerateOutput, error)
	GenerateStream(ctx context.Context, route RouteConfig, input GenerateInput, onEvent func(GenerateStreamEvent) error) (*GenerateOutput, error)
	ListModels(ctx context.Context, route RouteConfig) ([]ModelItem, error)
}

// NormalizeAdapter 规范化协议名；空值按历史默认使用 openai_responses，未知值保留给校验层处理。
func NormalizeAdapter(raw string) string {
	value := strings.TrimSpace(strings.ToLower(raw))
	if value == "" {
		return AdapterOpenAIResponses
	}
	return value
}

// AdapterCatalog returns an independent copy of the built-in protocol catalog.
// Host-only plugins cannot modify the set of routable transport adapters.
func AdapterCatalog() map[string]AdapterDescriptor {
	return maps.Clone(adapterCatalog)
}

func IsImplementedAdapter(raw string) bool {
	_, ok := adapterCatalog[NormalizeAdapter(raw)]
	return ok
}

func SupportsStreamingAdapter(raw string) bool {
	return adapterCatalog[NormalizeAdapter(raw)].Streaming
}

// SupportsImageGenerationStream applies the narrower model rules to image routes.
func SupportsImageGenerationStream(protocol, model string) bool {
	id := NormalizeAdapter(protocol)
	d := adapterCatalog[id]
	if !d.Streaming || (!d.ImageGeneration && !d.ImageEdit) {
		return false
	}
	switch id {
	case AdapterOpenAIImageGenerations:
		return openAIImageGenerationModelSupportsStream(model)
	case AdapterOpenAIImageEdits:
		return openAIImageEditModelSupportsStream(model)
	default:
		return true
	}
}

func IsImageGenerationAdapter(raw string) bool {
	return adapterCatalog[NormalizeAdapter(raw)].ImageGeneration
}

func IsImageEditAdapter(raw string) bool {
	return adapterCatalog[NormalizeAdapter(raw)].ImageEdit
}

func IsVideoGenerationAdapter(raw string) bool {
	return adapterCatalog[NormalizeAdapter(raw)].VideoGeneration
}

func DefaultEndpointForAdapter(raw string) string {
	return adapterCatalog[NormalizeAdapter(raw)].Endpoint
}

// Google Interactions replays opaque steps instead of a provider-side history ID.
func SupportsPreviousResponseID(raw string) bool {
	return adapterCatalog[NormalizeAdapter(raw)].PreviousResponseID
}

func SupportsNativeInputTokenCounting(protocol, model string) bool {
	return nativeInputTokenModels[model] && adapterCatalog[NormalizeAdapter(protocol)].NativeInputCounting
}
