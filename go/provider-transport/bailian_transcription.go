package transport

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
)

func buildBailianTranscriptionRequest(model string, input GenerateInput) (bailianRequest, error) {
	audioURL, audioData, err := bailianTranscriptionSource(input)
	if err != nil {
		return bailianRequest{}, err
	}
	if strings.HasPrefix(model, "qwen3-asr-flash") && !strings.Contains(model, "filetrans") {
		return buildBailianShortASR(model, input, audioURL, audioData), nil
	}
	if audioData != "" {
		return bailianRequest{}, fmt.Errorf("%w: file transcription requires a public audio URL", errBailianInput)
	}
	nativeInput := map[string]interface{}{"file_urls": []string{audioURL}}
	if _, exists := input.Options["context"]; !exists {
		if prompt := bailianTranscriptionPrompt(input); prompt != "" {
			nativeInput["context"] = prompt
		}
	} else {
		nativeInput["context"] = input.Options["context"]
	}
	parameters := bailianOptionSubset(input.Options, "channel_id", "keep_dialect", "vocabulary_id", "vocabulary", "language_hints", "disfluency_removal_enabled", "diarization_enabled", "speaker_count", "timestamp_alignment_enabled", "enable_itn", "special_word_filter", "audio_event_detection_enabled")
	if language := modelParamString(input.Options, "language"); language != "" {
		if _, exists := parameters["language_hints"]; !exists {
			parameters["language_hints"] = []string{language}
		}
	}
	if _, exists := parameters["timestamp_alignment_enabled"]; !exists && strings.ToLower(modelParamString(input.Options, "timestamps")) != "none" {
		parameters["timestamp_alignment_enabled"] = true
	}
	if value, exists := input.Options["diarization"]; exists {
		if _, explicit := parameters["diarization_enabled"]; !explicit {
			diarization, valid := value.(bool)
			if !valid {
				return bailianRequest{}, fmt.Errorf("%w: diarization must be a boolean", errBailianInput)
			}
			parameters["diarization_enabled"] = diarization
		}
	}
	if err = validateBailianInteger(parameters, "speaker_count", 1, 100); err != nil {
		return bailianRequest{}, err
	}
	return bailianRequest{path: bailianNativeBase + bailianTranscriptionPath, payload: bailianNativePayload(model, nativeInput, parameters), async: true}, nil
}

func (c *Client) parseBailianTranscription(ctx context.Context, route RouteConfig, parsed map[string]interface{}) (*GenerateOutput, error) {
	if _, exists := parsed["choices"]; exists {
		output, err := buildGenerateOutputFromParsedForAdapter(EndpointChatCompletions, AdapterBailianChat, parsed, false)
		if err != nil {
			return nil, err
		}
		output.Text = strings.TrimSpace(output.Text)
		if err := requireTranscriptText(output.Text); err != nil {
			return nil, fmt.Errorf("%w: %w", errBailianResponse, err)
		}
		asset, err := normalizedTranscriptAsset(NormalizedTranscript{Text: output.Text}, "", "")
		if err != nil {
			return nil, err
		}
		output.GeneratedAssets = append(output.GeneratedAssets, asset)
		return output, nil
	}
	task := asMap(parsed["output"])
	results := asSlice(task["results"])
	if len(results) != 1 {
		return nil, fmt.Errorf("%w: expected one transcription result", errBailianResponse)
	}
	result := asMap(results[0])
	if getString(result["subtask_status"]) != "SUCCEEDED" {
		return nil, fmt.Errorf("%w: transcription subtask failed: %s %s", errBailianResponse, getString(result["code"]), getString(result["message"]))
	}
	resultURL := getString(result["transcription_url"])
	if !bailianMediaURI(resultURL, false) {
		return nil, fmt.Errorf("%w: missing transcription_url", errBailianResponse)
	}
	// Result URLs carry their own storage signature. Never forward upstream keys
	// or custom headers to storage, even when both URLs share a host.
	downloadRoute := route
	downloadRoute.APIKey, downloadRoute.HeadersJSON = "", ""
	body, _, err := c.doMediaJSONRequest(ctx, downloadRoute, http.MethodGet, resultURL, nil)
	if err != nil {
		return nil, err
	}
	transcript, err := decodeBailianJSON(body)
	if err != nil {
		return nil, err
	}
	normalized, err := normalizeBailianTranscript(transcript)
	if err != nil {
		return nil, err
	}
	asset, err := normalizedTranscriptAsset(normalized, resultURL, getString(task[bailianTaskID]))
	if err != nil {
		return nil, err
	}
	return &GenerateOutput{ResponseID: getString(task[bailianTaskID]), Text: normalized.Text, Usage: bailianUsage(parsed), GeneratedAssets: []GeneratedAsset{asset}}, nil
}

func bailianTranscriptionSource(input GenerateInput) (string, string, error) {
	options := input.Options
	urls, err := bailianStringList(options, "file_urls", 1)
	if err != nil {
		return "", "", err
	}
	audioURL, audioData := modelParamString(options, "audio_url"), modelParamString(options, "audio_data")
	for _, message := range input.Messages {
		for _, part := range message.Parts {
			mimeType := strings.ToLower(strings.TrimSpace(part.MimeType))
			if part.Kind != ContentPartAudio && !(part.Kind == ContentPartFile && strings.HasPrefix(mimeType, "audio/")) {
				continue
			}
			if mimeType == "" && len(part.Data) > 0 {
				mimeType = strings.ToLower(http.DetectContentType(part.Data))
			}
			if len(part.Data) == 0 || !strings.HasPrefix(mimeType, "audio/") {
				return "", "", fmt.Errorf("%w: invalid canonical audio input", errBailianInput)
			}
			if audioURL != "" || audioData != "" || len(urls) > 0 {
				return "", "", fmt.Errorf("%w: specify exactly one audio source", errBailianInput)
			}
			audioData = "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(part.Data)
		}
	}
	count := len(urls)
	for _, source := range []string{audioURL, audioData} {
		if source != "" {
			count++
		}
	}
	if count != 1 {
		return "", "", fmt.Errorf("%w: specify exactly one audio source", errBailianInput)
	}
	if len(urls) > 0 {
		audioURL = urls[0]
	}
	if err = validateBailianASRSource(audioURL, audioData); err != nil {
		return "", "", err
	}
	return audioURL, audioData, nil
}
func validateBailianASRSource(audioURL, audioData string) error {
	if audioURL != "" && !bailianMediaURI(audioURL, false) {
		return fmt.Errorf("%w: invalid audio URL", errBailianInput)
	}
	if audioData != "" && (!strings.HasPrefix(audioData, "data:audio/") || !bailianMediaURI(audioData, true)) {
		return fmt.Errorf("%w: audio_data must be an audio data URI", errBailianInput)
	}
	return nil
}

func buildBailianShortASR(model string, input GenerateInput, audioURL, audioData string) bailianRequest {
	if audioURL == "" {
		audioURL = audioData
	}
	messages := []interface{}{}
	if contextText := bailianTranscriptionPrompt(input); contextText != "" {
		messages = append(messages, map[string]interface{}{valueRole01C0A112: valueSystemF78794CC, valueContent03EE2C26: contextText})
	}
	messages = append(messages, map[string]interface{}{valueRole01C0A112: valueUserD301E989, valueContent03EE2C26: []interface{}{map[string]interface{}{valueType5AC5AA71: "input_audio", "input_audio": map[string]interface{}{valueDataE4BFD03E: audioURL}}}})
	payload := map[string]interface{}{valueModel2D31E8EB: model, EndpointMessages: messages, "stream": false}
	if options, exists := input.Options["asr_options"]; exists {
		payload["asr_options"] = cloneMap(asMap(options))
	}
	if language := modelParamString(input.Options, "language"); language != "" {
		asrOptions := asMap(payload["asr_options"])
		if _, exists := asrOptions["language"]; !exists {
			asrOptions["language"] = language
			payload["asr_options"] = asrOptions
		}
	}
	return bailianRequest{path: "/compatible-mode/v1/chat/completions", payload: payload}
}

func bailianTranscriptText(transcript map[string]interface{}) (string, error) {
	normalized, err := normalizeBailianTranscript(transcript)
	if err != nil {
		return "", err
	}
	return normalized.Text, nil
}

func bailianTranscriptionPrompt(input GenerateInput) string {
	if prompt := modelParamString(input.Options, "prompt"); prompt != "" {
		return prompt
	}
	if prompt := transcriptSystemPrompt(input.Messages); prompt != "" {
		return prompt
	}
	return strings.TrimSpace(buildOpenAIImageGenerationPrompt(input.Messages))
}

func normalizeBailianTranscript(transcript map[string]interface{}) (NormalizedTranscript, error) {
	tracks := asSlice(transcript["transcripts"])
	if len(tracks) == 0 {
		return NormalizedTranscript{}, fmt.Errorf("%w: missing transcripts", errBailianResponse)
	}
	result := NormalizedTranscript{SchemaVersion: TranscriptSchemaVersion}
	if duration, ok := transcriptSecondsToMilliseconds(transcript["duration"]); ok {
		result.DurationMs = duration
	}
	texts := make([]string, 0, len(tracks))
	for _, rawTrack := range tracks {
		track := asMap(rawTrack)
		if language := strings.TrimSpace(getString(track["language"])); result.Language == "" && language != "" {
			result.Language = language
		}
		if result.DurationMs == 0 {
			if duration, ok := transcriptSecondsToMilliseconds(track["duration"]); ok {
				result.DurationMs = duration
			}
		}
		if text := strings.TrimSpace(getString(track[valueText1D495308])); text != "" {
			texts = append(texts, text)
		}
		for _, rawSentence := range asSlice(track["sentences"]) {
			sentence := asMap(rawSentence)
			segment := NormalizedTranscriptSegment{
				StartMs: int(toInt64(sentence["begin_time"])),
				EndMs:   int(toInt64(sentence["end_time"])),
				Text:    strings.TrimSpace(getString(sentence[valueText1D495308])),
				Speaker: strings.TrimSpace(getString(sentence["speaker_id"])),
				Words:   normalizeBailianWords(sentence["words"]),
			}
			result.Segments = append(result.Segments, segment)
		}
	}
	result.Text = strings.TrimSpace(strings.Join(texts, "\n"))
	if result.Text == "" {
		result.Text = normalizedTranscriptTextFromSegments(result.Segments)
	}
	if err := requireTranscriptText(result.Text); err != nil {
		return NormalizedTranscript{}, fmt.Errorf("%w: %w", errBailianResponse, err)
	}
	return result, nil
}

func normalizeBailianWords(raw interface{}) []NormalizedTranscriptWord {
	words := make([]NormalizedTranscriptWord, 0)
	for _, rawWord := range asSlice(raw) {
		word := asMap(rawWord)
		text := strings.TrimSpace(getString(word["word"]))
		if text == "" {
			text = strings.TrimSpace(getString(word[valueText1D495308]))
		}
		if text == "" {
			continue
		}
		words = append(words, NormalizedTranscriptWord{
			StartMs: int(toInt64(word["begin_time"])),
			EndMs:   int(toInt64(word["end_time"])),
			Text:    text,
		})
	}
	return words
}
