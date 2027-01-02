package transport

// This file contains only declarations so hosts can generate a static snapshot
// without linking the transport client into a process that cannot execute it.
const (
	AdapterBailianChat          = "bailian_chat_completions"
	AdapterBailianImage         = "bailian_image_generation"
	AdapterBailianVideo         = "bailian_video_generation"
	AdapterBailianWorld         = "bailian_world_generation"
	AdapterBailian3D            = "bailian_3d_generation"
	AdapterBailianSpeech        = "bailian_speech_generation"
	AdapterBailianAudio         = "bailian_audio_generation"
	AdapterBailianTranscription = "bailian_audio_transcription"
	AdapterBailianMusic         = "bailian_music_generation"
	AdapterBailianEmbedding     = "bailian_embeddings"
	AdapterBailianRerank        = "bailian_rerank"

	AdapterMiniMaxChat      = "minimax_chat_completions"
	AdapterMiniMaxAnthropic = "minimax_anthropic_messages"
	AdapterMiniMaxImage     = "minimax_image_generation"
	AdapterMiniMaxVideo     = "minimax_video_generation"
	AdapterMiniMaxSpeech    = "minimax_speech_generation"
	AdapterMiniMaxMusic     = "minimax_music_generation"
	AdapterMiMoSpeech       = "mimo_speech_generation"
	AdapterSenseAudioChat   = "senseaudio_chat_completions"
	AdapterSenseAudioImage  = "senseaudio_image_generation"
	AdapterSenseAudioVideo  = "senseaudio_video_generation"
	AdapterSenseAudioSpeech = "senseaudio_speech_generation"
	AdapterSenseAudioMusic  = "senseaudio_music_generation"

	AdapterOpenAIResponses        = "openai_responses"
	AdapterOpenRouterChat         = "openrouter_chat_completions"
	AdapterOpenRouterResponses    = "openrouter_responses"
	AdapterOpenAIChatCompletions  = "openai_chat_completions"
	AdapterOpenAIImageGenerations = "openai_image_generations"
	AdapterOpenAIImageEdits       = "openai_image_edits"
	AdapterOpenAISpeech           = "openai_speech_generation"
	AdapterOpenAITranscription    = "openai_audio_transcription"
	AdapterAnthropicMessages      = "anthropic_messages"
	AdapterGoogleInteractions     = "google_interactions"
	AdapterGoogleImageGeneration  = "google_image_generation"
	AdapterXAIResponses           = "xai_responses"
	AdapterXAIImage               = "xai_image"
	AdapterXAIImageEdits          = "xai_image_edits"
	AdapterVolcengineResponses    = "volcengine_responses"
	AdapterVolcengineImage        = "volcengine_image_generation"
	AdapterVolcengineVideo        = "volcengine_video_generation"
)

const (
	EndpointAudioGenerations       = "audio_generations"
	EndpointWorldGenerations       = "world_generations"
	Endpoint3DGenerations          = "3d_generations"
	EndpointAudioTranscriptions    = "audio_transcriptions"
	EndpointEmbeddings             = "embeddings"
	EndpointRerank                 = "rerank"
	EndpointResponses              = "responses"
	EndpointChatCompletions        = "chat_completions"
	EndpointInteractions           = "interactions"
	EndpointImageGenerations       = "image_generations"
	EndpointImageEdits             = "image_edits"
	EndpointMessages               = "messages"
	EndpointVideoGenerations       = "video_generations"
	EndpointSpeechGenerations      = "speech_generations"
	EndpointMusicGenerations       = "music_generations"
	EndpointContentGenerationTasks = "content_generation_tasks"
)

// AdapterDescriptor describes protocol support before model-specific and host
// restrictions. A streaming image protocol can still reject a particular model.
type AdapterDescriptor struct {
	NativeInputCounting bool
	Endpoint            string
	Streaming           bool
	PreviousResponseID  bool
	ImageGeneration     bool
	ImageEdit           bool
	VideoGeneration     bool
	Conversation        bool
	AudioGeneration     bool
}

// These models implement token counting on the selected generation protocol.
var nativeInputTokenModels = map[string]bool{
	"MiniMax-M3":                 true,
	"MiniMax-M3.1-Flash-Preview": true,
}

var adapterCatalog = map[string]AdapterDescriptor{
	AdapterBailianChat:            {Endpoint: EndpointChatCompletions, Streaming: true, Conversation: true},
	AdapterBailianImage:           {Endpoint: EndpointImageGenerations, ImageGeneration: true, ImageEdit: true},
	AdapterBailianVideo:           {Endpoint: EndpointVideoGenerations, VideoGeneration: true},
	AdapterBailianWorld:           {Endpoint: EndpointWorldGenerations},
	AdapterBailian3D:              {Endpoint: Endpoint3DGenerations},
	AdapterBailianSpeech:          {Endpoint: EndpointSpeechGenerations, AudioGeneration: true},
	AdapterBailianAudio:           {Endpoint: EndpointAudioGenerations, AudioGeneration: true},
	AdapterBailianTranscription:   {Endpoint: EndpointAudioTranscriptions},
	AdapterBailianMusic:           {Endpoint: EndpointMusicGenerations},
	AdapterBailianEmbedding:       {Endpoint: EndpointEmbeddings},
	AdapterBailianRerank:          {Endpoint: EndpointRerank},
	AdapterMiniMaxChat:            {Endpoint: EndpointChatCompletions, Streaming: true, Conversation: true},
	AdapterMiniMaxAnthropic:       {Endpoint: EndpointMessages, Streaming: true, Conversation: true, NativeInputCounting: true},
	AdapterMiniMaxImage:           {Endpoint: EndpointImageGenerations, ImageGeneration: true, ImageEdit: true},
	AdapterMiniMaxVideo:           {Endpoint: EndpointVideoGenerations, VideoGeneration: true},
	AdapterMiniMaxSpeech:          {Endpoint: EndpointSpeechGenerations, AudioGeneration: true},
	AdapterMiniMaxMusic:           {Endpoint: EndpointMusicGenerations},
	AdapterMiMoSpeech:             {Endpoint: EndpointChatCompletions, AudioGeneration: true},
	AdapterSenseAudioChat:         {Endpoint: EndpointChatCompletions, Streaming: true, Conversation: true},
	AdapterSenseAudioImage:        {Endpoint: EndpointImageGenerations, ImageGeneration: true, ImageEdit: true},
	AdapterSenseAudioVideo:        {Endpoint: EndpointVideoGenerations, VideoGeneration: true},
	AdapterSenseAudioSpeech:       {Endpoint: EndpointSpeechGenerations, AudioGeneration: true},
	AdapterSenseAudioMusic:        {Endpoint: EndpointMusicGenerations},
	AdapterOpenAIResponses:        {Endpoint: EndpointResponses, Streaming: true, PreviousResponseID: true, Conversation: true, NativeInputCounting: true},
	AdapterOpenRouterChat:         {Endpoint: EndpointChatCompletions, Streaming: true, Conversation: true},
	AdapterOpenRouterResponses:    {Endpoint: EndpointResponses, Streaming: true, Conversation: true},
	AdapterOpenAIChatCompletions:  {Endpoint: EndpointChatCompletions, Streaming: true, Conversation: true},
	AdapterOpenAIImageGenerations: {Endpoint: EndpointImageGenerations, Streaming: true, ImageGeneration: true},
	AdapterOpenAIImageEdits:       {Endpoint: EndpointImageEdits, Streaming: true, ImageEdit: true},
	AdapterOpenAISpeech:           {Endpoint: EndpointSpeechGenerations, AudioGeneration: true},
	AdapterOpenAITranscription:    {Endpoint: EndpointAudioTranscriptions},
	AdapterAnthropicMessages:      {Endpoint: EndpointMessages, Streaming: true, Conversation: true, NativeInputCounting: true},
	AdapterGoogleInteractions:     {Endpoint: EndpointInteractions, Streaming: true, Conversation: true},
	AdapterGoogleImageGeneration:  {Endpoint: EndpointImageGenerations, Streaming: true, ImageGeneration: true, ImageEdit: true},
	AdapterXAIResponses:           {Endpoint: EndpointResponses, Streaming: true, Conversation: true},
	AdapterXAIImage:               {Endpoint: EndpointImageGenerations, ImageGeneration: true},
	AdapterXAIImageEdits:          {Endpoint: EndpointImageEdits, ImageEdit: true},
	AdapterVolcengineResponses:    {Endpoint: EndpointResponses, Streaming: true, PreviousResponseID: true, Conversation: true},
	AdapterVolcengineImage:        {Endpoint: EndpointImageGenerations, ImageGeneration: true, ImageEdit: true},
	AdapterVolcengineVideo:        {Endpoint: EndpointContentGenerationTasks, VideoGeneration: true},
}
