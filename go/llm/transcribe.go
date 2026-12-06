package llm

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"slices"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
)

type TranscribeRequest struct {
	Path   string
	Format string
}

type Transcript struct {
	Text string
	Body string
}

var transcriptFormats = []string{"text", "json", "srt", "vtt", "verbose_json"}

func (l *LlamaCpp) Transcribe(ctx context.Context, req TranscribeRequest) (*Transcript, error) {
	format := cmp.Or(req.Format, "text")
	if !slices.Contains(transcriptFormats, format) {
		return nil, fmt.Errorf("format is text, json, srt, vtt or verbose_json, not %q", req.Format)
	}
	file, err := os.Open(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	var body []byte
	_, err = l.client.Audio.Transcriptions.New(ctx, openai.AudioTranscriptionNewParams{
		File:           openai.File(file, filepath.Base(req.Path), cmp.Or(mime.TypeByExtension(filepath.Ext(req.Path)), "application/octet-stream")),
		Model:          "whisper-1",
		ResponseFormat: openai.AudioResponseFormat(format),
	}, option.WithResponseBodyInto(&body))
	if err != nil {
		return nil, failed("request", err)
	}

	transcript := &Transcript{Text: string(body), Body: string(body)}
	if format == "json" || format == "verbose_json" {
		var parsed struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(body, &parsed)
		transcript.Text = parsed.Text
	}
	return transcript, nil
}
