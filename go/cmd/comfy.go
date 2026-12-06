package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

func generateCmd() *cobra.Command {
	generate := &cobra.Command{
		Use:     "generate <prompt>",
		Short:   "Make a picture from a description with the server's ComfyUI",
		Example: "  cllm generate \"a pelican on a pier at dawn\" -o pelican.png\n  cllm generate \"a logo sketch\" --width 512 --height 512",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			width, _ := c.Flags().GetInt("width")
			height, _ := c.Flags().GetInt("height")
			return rendered(c, "image", func(ctx context.Context, comfy *llm.Comfy) (*llm.Media, error) {
				return comfy.Generate(ctx, llm.ImageRequest{Prompt: strings.Join(args, " "), Width: width, Height: height})
			})
		},
	}
	generate.Flags().Int("width", 0, "width in pixels, 256 to 2048 in steps of 16 (the server's default when left out)")
	generate.Flags().Int("height", 0, "height in pixels, 256 to 2048 in steps of 16 (the server's default when left out)")
	generate.Flags().StringP("output", "o", "", "where to write the picture (default image.<ext>; - for stdout)")
	generate.Flags().Bool("open", false, "open the picture with the system viewer once it is written")
	return generate
}

func videoCmd() *cobra.Command {
	video := &cobra.Command{
		Use:     "video <prompt>",
		Short:   "Make a short silent clip from a description with the server's ComfyUI",
		Example: "  cllm video \"waves on a beach\" --seconds 2 -o waves.mp4",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			seconds, _ := c.Flags().GetInt("seconds")
			resolution, _ := c.Flags().GetString("resolution")
			return rendered(c, "video", func(ctx context.Context, comfy *llm.Comfy) (*llm.Media, error) {
				return comfy.Video(ctx, llm.VideoRequest{Prompt: strings.Join(args, " "), Seconds: seconds, Resolution: resolution})
			})
		},
	}
	video.Flags().Int("seconds", 0, "length in seconds, 1 to 5 (the server's default when left out; each second takes minutes)")
	video.Flags().String("resolution", "", "480p or 720p (the server's default when left out)")
	video.Flags().StringP("output", "o", "", "where to write the clip (default video.<ext>; - for stdout)")
	video.Flags().Bool("open", false, "open the clip with the system player once it is written")
	return video
}

var extensions = map[string]string{"image/png": "png", "image/webp": "webp", "image/jpeg": "jpg", "video/mp4": "mp4"}

func rendered(c *cobra.Command, kind string, render func(context.Context, *llm.Comfy) (*llm.Media, error)) error {
	comfy, err := llm.OpenComfy()
	if err != nil {
		return usage(err)
	}
	fmt.Fprintf(c.ErrOrStderr(), "Rendering the %s…\n", kind)
	media, err := render(c.Context(), comfy)
	if err != nil {
		return classified(err, "ComfyUI")
	}
	output, _ := c.Flags().GetString("output")
	if output == "-" {
		_, err := c.OutOrStdout().Write(media.Data)
		return err
	}
	if output == "" {
		output = kind + "." + extensions[media.MIME]
	}
	if err := os.WriteFile(output, media.Data, 0o644); err != nil {
		return err
	}
	fmt.Fprintln(c.OutOrStdout(), filepath.Clean(output))
	if show, _ := c.Flags().GetBool("open"); show {
		return opened(output)
	}
	return nil
}

func opened(path string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", path).Start()
	case "windows":
		return exec.Command("cmd", "/c", "start", "", path).Start()
	}
	return exec.Command("xdg-open", path).Start()
}
