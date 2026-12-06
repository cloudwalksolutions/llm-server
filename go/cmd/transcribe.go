package cmd

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func transcribeCmd() *cobra.Command {
	transcribe := &cobra.Command{
		Use:     "transcribe <audio-file>",
		Short:   "Turn a recording into text with the server's whisper",
		Example: "  cllm transcribe meeting.m4a\n  cllm transcribe talk.wav --format srt > talk.srt",
		Args:    cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			format, _ := c.Flags().GetString("format")
			client, cfg, err := clientFor(c)
			if err != nil {
				return err
			}
			fmt.Fprintf(c.ErrOrStderr(), "Transcribing %s…\n", filepath.Base(args[0]))
			transcript, err := client.Transcribe(c.Context(), llm.TranscribeRequest{Path: args[0], Format: format})
			if err != nil {
				return classified(err, cfg.BaseURL)
			}
			fmt.Fprint(c.OutOrStdout(), transcript.Body)
			return nil
		},
	}
	transcribe.Flags().String("format", "text", "what whisper writes: text, json, srt, vtt or verbose_json (which carries word timings)")
	return transcribe
}
