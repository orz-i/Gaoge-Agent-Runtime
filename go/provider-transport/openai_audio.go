package transport

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
)

type openAISpeechAdapter struct {
	client *Client
}

func (a *openAISpeechAdapter) Name() string { return AdapterOpenAISpeech }

func (a *openAISpeechAdapter) Generate(ctx context.Context, route RouteConfig, input GenerateInput) (*GenerateOutput, error) {
	return a.client.generateOpenAISpeech(ctx, route, input)
}

func (a *openAISpeechAdapter) GenerateStream(context.Context, RouteConfig, GenerateInput, func(GenerateStreamEvent) error) (*GenerateOutput, error) {
	return nil, ErrUnsupportedStream
}

func (a *openAISpeechAdapter) ListModels(ctx context.Context, route RouteConfig) ([]ModelItem, error) {
	return a.client.listModelsOpenAICompatible(ctx, route)
}

type openAITranscriptionAdapter struct {
	client *Client
}

func (a *openAITranscriptionAdapter) Name() string { return AdapterOpenAITranscription }

func (a *openAITranscriptionAdapter) Generate(ctx context.Context, route RouteConfig, input GenerateInput) (*GenerateOutput, error) {
	return a.client.generateOpenAITranscription(ctx, route, input)
}

func (a *openAITranscriptionAdapter) GenerateStream(context.Context, RouteConfig, GenerateInput, func(GenerateStreamEvent) error) (*GenerateOutput, error) {
	return nil, ErrUnsupportedStream
}

func (a *openAITranscriptionAdapter) ListModels(ctx context.Context, route RouteConfig) ([]ModelItem, error) {
	return a.client.listModelsOpenAICompatible(ctx, route)
}

func (c *Client) generateOpenAISpeech(ctx context.Context, route RouteConfig, input GenerateInput) (*GenerateOutput, error) {
	if err := rejectUnsupportedImageMask(input.ImageEditMask, AdapterOpenAISpeech); err != nil {
		return nil, err
	}
	text := strings.TrimSpace(buildOpenAIImageGenerationPrompt(input.Messages))
	if text == "" {
		return nil, fmt.Errorf("invalid OpenAI speech request: synthesis text is required")
	}
	requestBody, responseFormat, err := buildOpenAISpeechRequestBody(route.UpstreamModel, text, input.Options)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(requestBody)
	if err != nil {
		return nil, err
	}
	requestURL := buildOpenAIRequestURL(route.BaseURL, EndpointSpeechGenerations)
	if requestURL == "" {
		return nil, errCategory8FDD2C1D16
	}

	requestCtx, cancel := context.WithTimeout(ctx, resolveReadTimeout(route.ReadTimeoutMS))
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, requestURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	setBearerAuthHeader(req, route.APIKey)
	setOpenRouterAttributionHeaders(req, route)
	setAdditionalHeaders(req, route.HeadersJSON)

	resp, err := c.httpClientForRoute(route).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readUpstreamBody(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseUpstreamError(resp.StatusCode, body, upstreamDebugSnapshot(req, payload, resp, body))
	}
	if len(body) == 0 {
		return nil, attachUpstreamDebug(fmt.Errorf("invalid OpenAI speech response: empty audio body"), openAISpeechDebugSnapshot(req, payload, resp, 0))
	}

	mimeType := openAISpeechResponseMIME(resp.Header.Get("Content-Type"), responseFormat)
	metadata := map[string]interface{}{"format": responseFormat}
	if duration, ok := wavDurationSeconds(body); ok {
		metadata["durationSeconds"] = duration
	}
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	debug := openAISpeechDebugSnapshot(req, payload, resp, len(body))
	return &GenerateOutput{
		GeneratedAssets: []GeneratedAsset{{
			Kind:         GeneratedAssetKindAudio,
			B64JSON:      base64.StdEncoding.EncodeToString(body),
			MIMEType:     mimeType,
			MetadataJSON: string(metadataJSON),
		}},
		Debug: debug,
	}, nil
}

func buildOpenAISpeechRequestBody(model, text string, options map[string]interface{}) (map[string]interface{}, string, error) {
	responseFormat, err := openAISpeechResponseFormat(options)
	if err != nil {
		return nil, "", err
	}
	voice := modelParamString(options, "voice")
	if voice == "" {
		voice = "alloy"
	}
	payload := map[string]interface{}{
		"model":           strings.TrimSpace(model),
		"input":           text,
		"voice":           voice,
		"response_format": responseFormat,
	}
	if _, exists := options["speed"]; exists {
		speed, valid := modelParamFloat(options, "speed")
		if !valid || math.IsNaN(speed) || math.IsInf(speed, 0) || speed < 0.25 || speed > 4 {
			return nil, "", fmt.Errorf("invalid OpenAI speech request: speed must be finite and in [0.25,4.0]")
		}
		payload["speed"] = speed
	}
	if style := modelParamString(options, "style"); style != "" {
		payload["instructions"] = style
	} else if instructions := modelParamString(options, "instructions"); instructions != "" {
		payload["instructions"] = instructions
	}
	applyProviderOptions(payload, modelParamMap(options, "providerOptions"), "model", "input")
	return payload, responseFormat, nil
}

func openAISpeechResponseFormat(options map[string]interface{}) (string, error) {
	for _, key := range []string{"outputFormat", "format", "response_format"} {
		raw, exists := options[key]
		if !exists {
			continue
		}
		value, ok := raw.(string)
		if !ok {
			return "", fmt.Errorf("invalid OpenAI speech request: %s must be a string", key)
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		switch value {
		case "mp3", "opus", "aac", "flac", "wav", "pcm":
			return value, nil
		default:
			return "", fmt.Errorf("invalid OpenAI speech request: unsupported response format %q", value)
		}
	}
	return "mp3", nil
}

func openAISpeechResponseMIME(contentType, responseFormat string) string {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil {
		mediaType = strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0])
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if strings.HasPrefix(mediaType, "audio/") {
		return mediaType
	}
	if mediaType != "application/octet-stream" {
		mediaType = ""
	}
	if fallback, ok := map[string]string{
		"mp3":  "audio/mpeg",
		"wav":  "audio/wav",
		"opus": "audio/opus",
		"aac":  "audio/aac",
		"flac": "audio/flac",
		"pcm":  "audio/pcm",
	}[responseFormat]; ok {
		return fallback
	}
	return "application/octet-stream"
}

func openAISpeechDebugSnapshot(req *http.Request, payload []byte, resp *http.Response, size int) *UpstreamDebugSnapshot {
	return upstreamDebugSnapshot(req, payload, resp, []byte(fmt.Sprintf("[binary audio: %d bytes]", size)))
}

func wavDurationSeconds(body []byte) (float64, bool) {
	if len(body) < 12 || string(body[:4]) != "RIFF" || string(body[8:12]) != "WAVE" {
		return 0, false
	}
	var byteRate uint32
	var dataSize uint32
	var pcm bool
	var offset = 12
	for offset+8 <= len(body) {
		chunkID := string(body[offset : offset+4])
		chunkSize := binary.LittleEndian.Uint32(body[offset+4 : offset+8])
		chunkStart := offset + 8
		if chunkStart > len(body) || uint64(chunkSize) > uint64(len(body)-chunkStart) {
			return 0, false
		}
		chunkEnd := chunkStart + int(chunkSize)
		switch chunkID {
		case "fmt ":
			if chunkSize < 16 {
				return 0, false
			}
			format := binary.LittleEndian.Uint16(body[chunkStart : chunkStart+2])
			channels := binary.LittleEndian.Uint16(body[chunkStart+2 : chunkStart+4])
			sampleRate := binary.LittleEndian.Uint32(body[chunkStart+4 : chunkStart+8])
			byteRate = binary.LittleEndian.Uint32(body[chunkStart+8 : chunkStart+12])
			blockAlign := binary.LittleEndian.Uint16(body[chunkStart+12 : chunkStart+14])
			bitsPerSample := binary.LittleEndian.Uint16(body[chunkStart+14 : chunkStart+16])
			pcm = format == 1 && channels > 0 && sampleRate > 0 && byteRate > 0 && blockAlign > 0 && bitsPerSample > 0
		case "data":
			dataSize = chunkSize
		}
		offset = chunkEnd
		if offset%2 != 0 {
			offset++
		}
	}
	if !pcm || dataSize == 0 || byteRate == 0 {
		return 0, false
	}
	return float64(dataSize) / float64(byteRate), true
}

type openAITranscriptionAudio struct {
	data     []byte
	mimeType string
	fileName string
}

func (c *Client) generateOpenAITranscription(ctx context.Context, route RouteConfig, input GenerateInput) (*GenerateOutput, error) {
	if err := rejectUnsupportedImageMask(input.ImageEditMask, AdapterOpenAITranscription); err != nil {
		return nil, err
	}
	audio, err := openAITranscriptionAudioInput(input)
	if err != nil {
		return nil, err
	}
	timestamps, err := openAITranscriptionTimestamps(input.Options)
	if err != nil {
		return nil, err
	}
	if _, exists := input.Options["temperature"]; exists {
		temperature, valid := modelParamFloat(input.Options, "temperature")
		if !valid || math.IsNaN(temperature) || math.IsInf(temperature, 0) {
			return nil, fmt.Errorf("invalid OpenAI transcription request: temperature must be finite")
		}
	}

	requestCtx, cancel := context.WithTimeout(ctx, resolveReadTimeout(route.ReadTimeoutMS))
	defer cancel()
	send := func(responseFormat string, granularities []string) ([]byte, *http.Response, *http.Request, []byte, error) {
		payload, contentType, debugPayload, buildErr := buildOpenAITranscriptionMultipart(route.UpstreamModel, audio, input, responseFormat, granularities)
		if buildErr != nil {
			return nil, nil, nil, nil, buildErr
		}
		requestURL := buildOpenAIRequestURL(route.BaseURL, EndpointAudioTranscriptions)
		if requestURL == "" {
			return nil, nil, nil, nil, errCategory8FDD2C1D16
		}
		req, requestErr := http.NewRequestWithContext(requestCtx, http.MethodPost, requestURL, bytes.NewReader(payload))
		if requestErr != nil {
			return nil, nil, nil, nil, requestErr
		}
		req.Header.Set("Content-Type", contentType)
		setBearerAuthHeader(req, route.APIKey)
		setOpenRouterAttributionHeaders(req, route)
		setAdditionalHeaders(req, route.HeadersJSON)
		resp, requestErr := c.httpClientForRoute(route).Do(req)
		if requestErr != nil {
			return nil, nil, nil, nil, requestErr
		}
		body, readErr := readUpstreamBody(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, resp, req, debugPayload, readErr
		}
		return body, resp, req, debugPayload, nil
	}

	responseFormat, granularities := openAITranscriptionResponseFormat(timestamps)
	body, resp, req, debugPayload, err := send(responseFormat, granularities)
	if err != nil {
		return nil, err
	}
	if responseFormat == "verbose_json" && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) {
		body, resp, req, debugPayload, err = send("json", nil)
		if err != nil {
			return nil, err
		}
	}
	debug := upstreamDebugSnapshot(req, debugPayload, resp, body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseUpstreamError(resp.StatusCode, body, debug)
	}
	transcript, err := parseOpenAITranscription(body)
	if err != nil {
		return nil, attachUpstreamDebug(err, debug)
	}
	asset, err := normalizedTranscriptAsset(transcript, "", "")
	if err != nil {
		return nil, attachUpstreamDebug(err, debug)
	}
	return &GenerateOutput{
		Text:            transcript.Text,
		GeneratedAssets: []GeneratedAsset{asset},
		RawJSON:         string(body),
		Debug:           debug,
	}, nil
}

func openAITranscriptionAudioInput(input GenerateInput) (openAITranscriptionAudio, error) {
	for _, message := range input.Messages {
		for _, part := range message.Parts {
			mimeType := strings.ToLower(strings.TrimSpace(part.MimeType))
			if part.Kind != ContentPartAudio && !(part.Kind == ContentPartFile && strings.HasPrefix(mimeType, "audio/")) {
				continue
			}
			if len(part.Data) == 0 {
				return openAITranscriptionAudio{}, fmt.Errorf("invalid OpenAI transcription request: audio data is empty")
			}
			if mimeType == "" {
				mimeType = strings.ToLower(http.DetectContentType(part.Data))
			}
			if !strings.HasPrefix(mimeType, "audio/") {
				return openAITranscriptionAudio{}, fmt.Errorf("invalid OpenAI transcription request: audio MIME type is required")
			}
			fileName := strings.TrimSpace(part.FileName)
			if fileName == "" {
				fileName = openAITranscriptionFileName(mimeType)
			}
			return openAITranscriptionAudio{data: part.Data, mimeType: mimeType, fileName: fileName}, nil
		}
	}

	dataURI := modelParamString(input.Options, "audio_data")
	if dataURI == "" {
		return openAITranscriptionAudio{}, fmt.Errorf("invalid OpenAI transcription request: audio input is required")
	}
	mimeType, data, err := decodeAudioDataURI(dataURI)
	if err != nil {
		return openAITranscriptionAudio{}, err
	}
	return openAITranscriptionAudio{data: data, mimeType: mimeType, fileName: openAITranscriptionFileName(mimeType)}, nil
}

func decodeAudioDataURI(dataURI string) (string, []byte, error) {
	parts := strings.SplitN(dataURI, ",", 2)
	if len(parts) != 2 || !strings.HasPrefix(strings.ToLower(parts[0]), "data:audio/") || !strings.Contains(strings.ToLower(parts[0]), ";base64") {
		return "", nil, fmt.Errorf("invalid OpenAI transcription request: audio_data must be an audio base64 data URI")
	}
	mimeType := strings.TrimSpace(strings.SplitN(parts[0], ";", 2)[0])
	mimeType = strings.ToLower(strings.TrimPrefix(mimeType, "data:"))
	data, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil || len(data) == 0 {
		return "", nil, fmt.Errorf("invalid OpenAI transcription request: audio_data is empty or invalid base64")
	}
	return mimeType, data, nil
}

func openAITranscriptionFileName(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "audio/wav", "audio/x-wav":
		return "audio.wav"
	case "audio/mpeg", "audio/mp3":
		return "audio.mp3"
	case "audio/webm":
		return "audio.webm"
	case "audio/mp4", "audio/x-m4a":
		return "audio.m4a"
	case "audio/ogg":
		return "audio.ogg"
	case "audio/flac":
		return "audio.flac"
	default:
		return "audio.bin"
	}
}

func openAITranscriptionTimestamps(options map[string]interface{}) (string, error) {
	raw, exists := options["timestamps"]
	if exists {
		value, ok := raw.(string)
		if !ok {
			return "", fmt.Errorf("invalid OpenAI transcription request: timestamps must be segment, word, or none")
		}
		timestamps := strings.ToLower(strings.TrimSpace(value))
		if timestamps == "" {
			return "segment", nil
		}
		switch timestamps {
		case "segment", "word", "none":
			return timestamps, nil
		default:
			return "", fmt.Errorf("invalid OpenAI transcription request: timestamps must be segment, word, or none")
		}
	}
	return "segment", nil
}

func openAITranscriptionResponseFormat(timestamps string) (string, []string) {
	if timestamps == "none" {
		return "json", nil
	}
	if timestamps == "word" {
		return "verbose_json", []string{"segment", "word"}
	}
	return "verbose_json", []string{"segment"}
}

func buildOpenAITranscriptionMultipart(model string, audio openAITranscriptionAudio, input GenerateInput, responseFormat string, granularities []string) ([]byte, string, []byte, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	fields := map[string]string{
		"model":           strings.TrimSpace(model),
		"response_format": responseFormat,
	}
	if language := modelParamString(input.Options, "language"); language != "" {
		fields["language"] = language
	}
	if prompt := openAITranscriptionPrompt(input); prompt != "" {
		fields["prompt"] = prompt
	}
	if _, exists := input.Options["temperature"]; exists {
		temperature, _ := modelParamFloat(input.Options, "temperature")
		fields["temperature"] = strconv.FormatFloat(temperature, 'f', -1, 64)
	}
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			return nil, "", nil, err
		}
	}
	for _, granularity := range granularities {
		if err := writer.WriteField("timestamp_granularities[]", granularity); err != nil {
			return nil, "", nil, err
		}
	}
	if err := writeOpenAITranscriptionFile(writer, audio); err != nil {
		return nil, "", nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, "", nil, err
	}
	debugPayload, err := json.Marshal(map[string]interface{}{
		"multipart":              true,
		"fields":                 fields,
		"timestampGranularities": granularities,
		"file": map[string]interface{}{
			"filename": audio.fileName,
			"mimeType": audio.mimeType,
			"bytes":    len(audio.data),
		},
	})
	if err != nil {
		return nil, "", nil, err
	}
	return body.Bytes(), writer.FormDataContentType(), debugPayload, nil
}

func openAITranscriptionPrompt(input GenerateInput) string {
	if prompt := modelParamString(input.Options, "prompt"); prompt != "" {
		return prompt
	}
	return transcriptSystemPrompt(input.Messages)
}

func writeOpenAITranscriptionFile(writer *multipart.Writer, audio openAITranscriptionAudio) error {
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, escapeMultipartQuote(audio.fileName)))
	header.Set("Content-Type", audio.mimeType)
	part, err := writer.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = part.Write(audio.data)
	return err
}

func parseOpenAITranscription(body []byte) (NormalizedTranscript, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	parsed := map[string]interface{}{}
	if err := decoder.Decode(&parsed); err != nil {
		return NormalizedTranscript{}, fmt.Errorf("invalid OpenAI transcription response: %w", err)
	}
	transcript := NormalizedTranscript{SchemaVersion: TranscriptSchemaVersion, Language: strings.TrimSpace(getString(parsed["language"]))}
	if duration, ok := transcriptSecondsToMilliseconds(parsed["duration"]); ok {
		transcript.DurationMs = duration
	}
	for _, raw := range asSlice(parsed["segments"]) {
		segment := asMap(raw)
		item := NormalizedTranscriptSegment{
			StartMs: transcriptTimeMilliseconds(segment["start"]),
			EndMs:   transcriptTimeMilliseconds(segment["end"]),
			Text:    strings.TrimSpace(getString(segment["text"])),
			Speaker: strings.TrimSpace(getString(segment["speaker"])),
			Words:   parseOpenAITranscriptWords(segment["words"]),
		}
		transcript.Segments = append(transcript.Segments, item)
	}
	topLevelWords := parseOpenAITranscriptWords(parsed["words"])
	if len(transcript.Segments) == 0 && len(topLevelWords) > 0 {
		wordTexts := make([]string, 0, len(topLevelWords))
		for _, word := range topLevelWords {
			wordTexts = append(wordTexts, word.Text)
		}
		transcript.Segments = []NormalizedTranscriptSegment{{
			StartMs: transcriptWordBoundary(topLevelWords, true),
			EndMs:   transcriptWordBoundary(topLevelWords, false),
			Text:    strings.Join(wordTexts, " "),
			Words:   topLevelWords,
		}}
	}
	if len(topLevelWords) > 0 && len(transcript.Segments) > 0 && len(asSlice(parsed["segments"])) > 0 {
		attachOpenAITranscriptWords(transcript.Segments, topLevelWords)
	}
	transcript.Text = strings.TrimSpace(getString(parsed["text"]))
	if transcript.Text == "" {
		transcript.Text = normalizedTranscriptTextFromSegments(transcript.Segments)
	}
	if transcript.Text == "" && len(topLevelWords) > 0 {
		words := make([]string, 0, len(topLevelWords))
		for _, word := range topLevelWords {
			words = append(words, word.Text)
		}
		transcript.Text = strings.Join(words, " ")
	}
	_, hasTextField := parsed["text"]
	if transcript.Text == "" && !hasTextField {
		return NormalizedTranscript{}, requireTranscriptText(transcript.Text)
	}
	return transcript, nil
}

func transcriptTimeMilliseconds(raw interface{}) int {
	if value, ok := transcriptSecondsToMilliseconds(raw); ok {
		return value
	}
	return 0
}

func parseOpenAITranscriptWords(raw interface{}) []NormalizedTranscriptWord {
	words := make([]NormalizedTranscriptWord, 0)
	for _, item := range asSlice(raw) {
		word := asMap(item)
		text := strings.TrimSpace(getString(word["word"]))
		if text == "" {
			text = strings.TrimSpace(getString(word["text"]))
		}
		if text == "" {
			continue
		}
		words = append(words, NormalizedTranscriptWord{
			StartMs: transcriptTimeMilliseconds(word["start"]),
			EndMs:   transcriptTimeMilliseconds(word["end"]),
			Text:    text,
		})
	}
	return words
}

func transcriptWordBoundary(words []NormalizedTranscriptWord, start bool) int {
	if len(words) == 0 {
		return 0
	}
	value := words[0].StartMs
	if !start {
		value = words[0].EndMs
	}
	for _, word := range words[1:] {
		candidate := word.StartMs
		if !start {
			candidate = word.EndMs
		}
		if (start && candidate < value) || (!start && candidate > value) {
			value = candidate
		}
	}
	return value
}

func attachOpenAITranscriptWords(segments []NormalizedTranscriptSegment, words []NormalizedTranscriptWord) {
	for _, word := range words {
		point := word.StartMs
		if word.EndMs > word.StartMs {
			point = word.StartMs + (word.EndMs-word.StartMs)/2
		}
		for index := range segments {
			if point < segments[index].StartMs || point > segments[index].EndMs {
				continue
			}
			if transcriptSegmentHasWord(segments[index].Words, word) {
				break
			}
			segments[index].Words = append(segments[index].Words, word)
			break
		}
	}
}

func transcriptSegmentHasWord(words []NormalizedTranscriptWord, target NormalizedTranscriptWord) bool {
	for _, word := range words {
		if word.StartMs == target.StartMs && word.EndMs == target.EndMs && word.Text == target.Text {
			return true
		}
	}
	return false
}
