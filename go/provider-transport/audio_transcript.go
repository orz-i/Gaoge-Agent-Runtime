package transport

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

const TranscriptSchemaVersion = "transcript.v1"

type NormalizedTranscript struct {
	SchemaVersion string                        `json:"schemaVersion"`
	Language      string                        `json:"language,omitempty"`
	DurationMs    int                           `json:"durationMs,omitempty"`
	Text          string                        `json:"text"`
	Segments      []NormalizedTranscriptSegment `json:"segments,omitempty"`
}

type NormalizedTranscriptSegment struct {
	StartMs int                        `json:"startMs"`
	EndMs   int                        `json:"endMs"`
	Text    string                     `json:"text"`
	Speaker string                     `json:"speaker,omitempty"`
	Words   []NormalizedTranscriptWord `json:"words,omitempty"`
}

type NormalizedTranscriptWord struct {
	StartMs int    `json:"startMs"`
	EndMs   int    `json:"endMs"`
	Text    string `json:"text"`
}

func marshalNormalizedTranscript(transcript NormalizedTranscript) (string, error) {
	transcript.SchemaVersion = TranscriptSchemaVersion
	transcript.Text = strings.TrimSpace(transcript.Text)
	metadata, err := json.Marshal(transcript)
	if err != nil {
		return "", err
	}
	return string(metadata), nil
}

func normalizedTranscriptAsset(transcript NormalizedTranscript, resultURL, externalID string) (GeneratedAsset, error) {
	metadata, err := marshalNormalizedTranscript(transcript)
	if err != nil {
		return GeneratedAsset{}, err
	}
	return GeneratedAsset{
		Kind:         "transcript",
		URL:          resultURL,
		MIMEType:     "application/json",
		ExternalID:   externalID,
		MetadataJSON: metadata,
	}, nil
}

func transcriptSecondsToMilliseconds(raw interface{}) (int, bool) {
	seconds, valid := modelParamFloat(map[string]interface{}{"value": raw}, "value")
	if !valid || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return 0, false
	}
	return int(math.Round(seconds * 1000)), true
}

func transcriptSystemPrompt(messages []Message) string {
	for _, message := range messages {
		if normalizeRole(message.Role) != "system" {
			continue
		}
		if text := strings.TrimSpace(messagePromptText(message)); text != "" {
			return text
		}
	}
	return ""
}

func normalizedTranscriptTextFromSegments(segments []NormalizedTranscriptSegment) string {
	texts := make([]string, 0, len(segments))
	for _, segment := range segments {
		if text := strings.TrimSpace(segment.Text); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, "\n")
}

func requireTranscriptText(text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("invalid transcription response: empty transcript")
	}
	return nil
}
