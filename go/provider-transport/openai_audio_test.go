package transport

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAISpeechAdapterGeneratesAudioAndNormalizesMIME(t *testing.T) {
	wav := testWAVAudio(8000, 8000)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		require.Equal(t, "/v1/audio/speech", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		var payload map[string]interface{}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		require.Equal(t, "kokoro-1", payload["model"])
		require.Equal(t, "Read this aloud.", payload["input"])
		require.Equal(t, "custom-voice", payload["voice"])
		require.Equal(t, "wav", payload["response_format"])
		require.Equal(t, 1.25, payload["speed"])
		require.Equal(t, "warm", payload["instructions"])
		w.Header().Set("Content-Type", "application/octet-stream; charset=binary")
		_, _ = w.Write(wav)
	}))
	defer server.Close()

	output, err := newTestProviderClient().Generate(t.Context(), RouteConfig{
		Protocol:      AdapterOpenAISpeech,
		BaseURL:       server.URL + "/v1/",
		UpstreamModel: "kokoro-1",
	}, GenerateInput{
		Messages: []Message{{Role: valueUserD301E989, Content: "Read this aloud."}},
		Options: map[string]interface{}{
			"voice":  "custom-voice",
			"format": "wav",
			"speed":  1.25,
			"style":  "warm",
		},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, requests.Load())
	require.Len(t, output.GeneratedAssets, 1)
	asset := output.GeneratedAssets[0]
	require.Equal(t, GeneratedAssetKindAudio, asset.Kind)
	require.Equal(t, "audio/wav", asset.MIMEType)
	require.Equal(t, wav, mustDecodeBase64(t, asset.B64JSON))
	require.JSONEq(t, `{"format":"wav","durationSeconds":0.5}`, asset.MetadataJSON)
	require.NotContains(t, output.Debug.Response.Body, string(wav))
	require.Equal(t, "[binary audio: 8044 bytes]", output.Debug.Response.Body)
}

func TestOpenAISpeechAdapterDefaultsAndValidates(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "mp3")
	}))
	defer server.Close()

	output, err := newTestProviderClient().Generate(t.Context(), RouteConfig{Protocol: AdapterOpenAISpeech, BaseURL: server.URL, UpstreamModel: "tts"}, GenerateInput{
		Messages: []Message{{Role: valueUserD301E989, Content: "hello"}},
	})
	require.NoError(t, err)
	require.Equal(t, "audio/mpeg", output.GeneratedAssets[0].MIMEType)

	_, err = newTestProviderClient().Generate(t.Context(), RouteConfig{Protocol: AdapterOpenAISpeech, BaseURL: server.URL, UpstreamModel: "tts"}, GenerateInput{
		Messages: []Message{{Role: valueUserD301E989, Content: "   "}},
	})
	require.ErrorContains(t, err, "synthesis text is required")
	require.EqualValues(t, 1, requests.Load())

	_, err = newTestProviderClient().Generate(t.Context(), RouteConfig{Protocol: AdapterOpenAISpeech, BaseURL: server.URL, UpstreamModel: "tts"}, GenerateInput{
		Messages: []Message{{Role: valueUserD301E989, Content: "hello"}},
		Options:  map[string]interface{}{"speed": 4.1},
	})
	require.ErrorContains(t, err, "speed must be finite")
}

func TestOpenAISpeechAdapterMapsHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":{"message":"voice is invalid"}}`)
	}))
	defer server.Close()

	_, err := newTestProviderClient().Generate(t.Context(), RouteConfig{Protocol: AdapterOpenAISpeech, BaseURL: server.URL, UpstreamModel: "tts"}, GenerateInput{
		Messages: []Message{{Role: valueUserD301E989, Content: "hello"}},
	})
	var upstream *UpstreamError
	require.ErrorAs(t, err, &upstream)
	require.Equal(t, http.StatusUnprocessableEntity, upstream.StatusCode)
	require.Equal(t, "voice is invalid", upstream.Message)
}

func TestOpenAITranscriptionAdapterNormalizesMultipartVerboseJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/audio/transcriptions", r.URL.Path)
		require.NoError(t, r.ParseMultipartForm(1<<20))
		require.Equal(t, []string{"whisper-large"}, r.MultipartForm.Value["model"])
		require.Equal(t, []string{"verbose_json"}, r.MultipartForm.Value["response_format"])
		require.Equal(t, []string{"segment", "word"}, r.MultipartForm.Value["timestamp_granularities[]"])
		require.Equal(t, []string{"en"}, r.MultipartForm.Value["language"])
		require.Equal(t, []string{"transcribe names"}, r.MultipartForm.Value["prompt"])
		files := r.MultipartForm.File["file"]
		require.Len(t, files, 1)
		require.Equal(t, "audio.wav", files[0].Filename)
		require.Equal(t, "audio/wav", files[0].Header.Get("Content-Type"))
		file, fileErr := files[0].Open()
		require.NoError(t, fileErr)
		data, readErr := io.ReadAll(file)
		require.NoError(t, file.Close())
		require.NoError(t, readErr)
		require.Equal(t, []byte("wav-bytes"), data)
		_, _ = io.WriteString(w, `{"text":"hello world","language":"en","duration":1.234,"segments":[{"start":0,"end":0.6,"text":"hello"},{"start":0.6,"end":1.234,"text":"world"}],"words":[{"start":0.1,"end":0.2,"word":"hello"},{"start":0.7,"end":0.8,"word":"world"}]}`)
	}))
	defer server.Close()

	output, err := newTestProviderClient().Generate(t.Context(), RouteConfig{Protocol: AdapterOpenAITranscription, BaseURL: server.URL, UpstreamModel: "whisper-large"}, GenerateInput{
		Messages: []Message{
			{Role: "system", Content: "system prompt"},
			{Role: valueUserD301E989, Parts: []ContentPart{{Kind: ContentPartAudio, MimeType: "audio/wav", Data: []byte("wav-bytes")}}},
		},
		Options: map[string]interface{}{"language": "en", "prompt": "transcribe names", "timestamps": "word", "temperature": 0.2},
	})
	require.NoError(t, err)
	require.Equal(t, "hello world", output.Text)
	require.Contains(t, output.RawJSON, `"duration":1.234`)
	var transcript NormalizedTranscript
	require.NoError(t, json.Unmarshal([]byte(output.GeneratedAssets[0].MetadataJSON), &transcript))
	require.Equal(t, TranscriptSchemaVersion, transcript.SchemaVersion)
	require.Equal(t, 1234, transcript.DurationMs)
	require.Len(t, transcript.Segments, 2)
	require.Equal(t, 100, transcript.Segments[0].Words[0].StartMs)
	require.Equal(t, "world", transcript.Segments[1].Words[0].Text)
}

func TestOpenAITranscriptionAdapterFallsBackToJSON(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.NoError(t, r.ParseMultipartForm(1<<20))
		if calls.Load() == 1 {
			require.Equal(t, []string{"verbose_json"}, r.MultipartForm.Value["response_format"])
			require.Contains(t, r.MultipartForm.Value, "timestamp_granularities[]")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"verbose json unsupported"}}`)
			return
		}
		require.Equal(t, []string{"json"}, r.MultipartForm.Value["response_format"])
		require.NotContains(t, r.MultipartForm.Value, "timestamp_granularities[]")
		_, _ = io.WriteString(w, `{"text":"fallback transcript"}`)
	}))
	defer server.Close()

	output, err := newTestProviderClient().Generate(t.Context(), RouteConfig{Protocol: AdapterOpenAITranscription, BaseURL: server.URL, UpstreamModel: "asr"}, GenerateInput{
		Options: map[string]interface{}{"audio_data": "data:audio/mpeg;base64,QUJD"},
	})
	require.NoError(t, err)
	require.Equal(t, "fallback transcript", output.Text)
	require.EqualValues(t, 2, calls.Load())
}

func TestOpenAITranscriptionSingleProviderAttemptKeepsFirstError(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":{"message":"verbose json unsupported"}}`)
			}))
			defer server.Close()

			_, err := newTestProviderClient().Generate(t.Context(), RouteConfig{
				Protocol: AdapterOpenAITranscription, BaseURL: server.URL, UpstreamModel: "asr", SingleProviderAttempt: true,
			}, GenerateInput{Options: map[string]interface{}{"audio_data": "data:audio/mpeg;base64,QUJD"}})
			require.EqualValues(t, 1, calls.Load())
			var upstream *UpstreamError
			require.ErrorAs(t, err, &upstream)
			require.Equal(t, status, upstream.StatusCode)
			require.Equal(t, "verbose json unsupported", upstream.Message)
		})
	}
}

func TestOpenAITranscriptionAdapterAllowsSilentEmptyTextResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"text":"","segments":[]}`)
	}))
	defer server.Close()

	output, err := newTestProviderClient().Generate(t.Context(), RouteConfig{Protocol: AdapterOpenAITranscription, BaseURL: server.URL, UpstreamModel: "whisper-1"}, GenerateInput{
		Messages: []Message{{Role: valueUserD301E989, Parts: []ContentPart{{Kind: ContentPartAudio, MimeType: "audio/wav", Data: testWAVAudio(16000, 320)}}}},
	})
	require.NoError(t, err)
	require.Equal(t, "", output.Text)
	require.Len(t, output.GeneratedAssets, 1)
	require.Contains(t, output.GeneratedAssets[0].MetadataJSON, `"schemaVersion":"transcript.v1"`)
}

func TestBailianShortASRCanonicalAudioAndTranscriptEnvelope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/compatible-mode/v1/chat/completions", r.URL.Path)
		var payload map[string]interface{}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		asrOptions := asMap(payload["asr_options"])
		require.Equal(t, "zh", asrOptions["language"])
		messages := asSlice(payload[EndpointMessages])
		require.Len(t, messages, 2)
		content := asSlice(asMap(messages[1])[valueContent03EE2C26])
		data := getString(asMap(asMap(content[0])["input_audio"])[valueDataE4BFD03E])
		require.Equal(t, "data:audio/wav;base64,QUJD", data)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"recognized canonical audio"}}]}`)
	}))
	defer server.Close()

	output, err := newTestProviderClient().Generate(t.Context(), bailianFixtureRoute(server, AdapterBailianTranscription, "qwen3-asr-flash"), GenerateInput{
		Messages: []Message{
			{Role: "system", Content: "technical vocabulary"},
			{Role: valueUserD301E989, Parts: []ContentPart{{Kind: ContentPartAudio, MimeType: "audio/wav", Data: []byte("ABC")}}},
		},
		Options: map[string]interface{}{"language": "zh"},
	})
	require.NoError(t, err)
	require.Equal(t, "recognized canonical audio", output.Text)
	require.Len(t, output.GeneratedAssets, 1)
	require.Contains(t, output.GeneratedAssets[0].MetadataJSON, `"schemaVersion":"transcript.v1"`)
}

func TestAudioAdaptersAreRegisteredWithFixedEndpoints(t *testing.T) {
	require.True(t, IsImplementedAdapter(AdapterOpenAISpeech))
	require.True(t, IsImplementedAdapter(AdapterOpenAITranscription))
	require.False(t, SupportsStreamingAdapter(AdapterOpenAISpeech))
	require.False(t, SupportsStreamingAdapter(AdapterOpenAITranscription))
	require.Equal(t, EndpointSpeechGenerations, DefaultEndpointForAdapter(AdapterOpenAISpeech))
	require.Equal(t, EndpointAudioTranscriptions, DefaultEndpointForAdapter(AdapterOpenAITranscription))
	require.Equal(t, "http://192.168.1.13:8900/v1/audio/speech", buildOpenAIRequestURL("http://192.168.1.13:8900/v1/", EndpointSpeechGenerations))
}

func testWAVAudio(sampleRate, dataSize int) []byte {
	data := make([]byte, 44+dataSize)
	copy(data[0:4], "RIFF")
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	binary.LittleEndian.PutUint32(data[16:20], 16)
	binary.LittleEndian.PutUint16(data[20:22], 1)
	binary.LittleEndian.PutUint16(data[22:24], 1)
	binary.LittleEndian.PutUint32(data[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(data[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(data[32:34], 2)
	binary.LittleEndian.PutUint16(data[34:36], 16)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:44], uint32(dataSize))
	return data
}

func mustDecodeBase64(t *testing.T, value string) []byte {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(value)
	require.NoError(t, err)
	return decoded
}
