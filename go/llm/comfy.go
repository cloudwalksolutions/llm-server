package llm

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const defaultComfyTimeout = 20 * time.Minute

type ComfyConfig struct {
	Endpoint   string
	APIKey     string
	HTTPClient *http.Client
	Timeout    time.Duration
}

type Comfy struct {
	endpoint string
	http     *http.Client
	timeout  time.Duration
	status   *lastStatus
}

type ImageRequest struct {
	Prompt string
	Width  int
	Height int
}

type VideoRequest struct {
	Prompt     string
	Seconds    int
	Resolution string
}

type Media struct {
	MIME string
	Data []byte
}

func DefaultComfyConfig() (ComfyConfig, error) {
	saved, err := readConfigFile()
	if err != nil {
		return ComfyConfig{}, err
	}
	cfg := ComfyConfig{APIKey: cmp.Or(os.Getenv("COMFYUI_MCP_KEY"), saved.ComfyUIKey)}
	if host := HostURL(cmp.Or(os.Getenv("COMFYUI_API_HOST"), saved.ComfyUIHost)); host != "" {
		cfg.Endpoint = host + "/mcp"
	}
	return cfg, nil
}

func OpenComfy() (*Comfy, error) {
	cfg, err := DefaultComfyConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Endpoint == "" {
		return nil, errors.New("no ComfyUI configured: set COMFYUI_API_HOST, or comfyui_host in ~/.config/cllm/config.yaml")
	}
	return NewComfy(cfg), nil
}

func NewComfy(cfg ComfyConfig) *Comfy {
	base := cfg.HTTPClient
	if base == nil {
		base = &http.Client{}
	}
	status := &lastStatus{}
	client := *base
	client.Transport = &bearer{key: cfg.APIKey, next: cmp.Or(base.Transport, http.DefaultTransport), status: status}
	return &Comfy{endpoint: cfg.Endpoint, http: &client, timeout: cmp.Or(cfg.Timeout, defaultComfyTimeout), status: status}
}

func (c *Comfy) Generate(ctx context.Context, req ImageRequest) (*Media, error) {
	args := map[string]any{"prompt": req.Prompt}
	if req.Width > 0 {
		args["width"] = req.Width
	}
	if req.Height > 0 {
		args["height"] = req.Height
	}
	return c.render(ctx, "generate", args)
}

func (c *Comfy) Video(ctx context.Context, req VideoRequest) (*Media, error) {
	args := map[string]any{"prompt": req.Prompt}
	if req.Seconds > 0 {
		args["seconds"] = req.Seconds
	}
	if req.Resolution != "" {
		args["resolution"] = req.Resolution
	}
	return c.render(ctx, "video", args)
}

var jobID = regexp.MustCompile(`job_id "([^"]+)"`)

func (c *Comfy) render(ctx context.Context, tool string, args map[string]any) (*Media, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "cloudwalk-llm", Version: "dev"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: c.endpoint, HTTPClient: c.http}, nil)
	if err != nil {
		return nil, c.failed(err)
	}
	defer func() { _ = session.Close() }()

	for {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			return nil, c.failed(err)
		}
		text := spoken(result)
		if result.IsError {
			return nil, fmt.Errorf("comfyui: %s", text)
		}
		if media := shown(result); media != nil {
			return media, nil
		}
		job := jobID.FindStringSubmatch(text)
		if job == nil {
			return nil, fmt.Errorf("comfyui answered with neither a picture nor a job: %s", text)
		}
		tool, args = "get_job", map[string]any{"job_id": job[1]}
	}
}

func (c *Comfy) failed(err error) error {
	if status, body := c.status.take(); status >= 400 {
		return &Error{StatusCode: status, Body: body}
	}
	return fmt.Errorf("comfyui request failed: %w", err)
}

func spoken(result *mcp.CallToolResult) string {
	var lines []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			lines = append(lines, text.Text)
		}
	}
	return strings.Join(lines, "\n")
}

func shown(result *mcp.CallToolResult) *Media {
	image, ok := result.Meta["image"].(map[string]any)
	if !ok {
		return nil
	}
	mime, _ := image["mimeType"].(string)
	encoded, _ := image["data"].(string)
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil
	}
	return &Media{MIME: mime, Data: data}
}

type lastStatus struct {
	code int
	body string
}

func (s *lastStatus) take() (int, string) {
	return s.code, s.body
}

type bearer struct {
	key    string
	next   http.RoundTripper
	status *lastStatus
}

func (b *bearer) RoundTrip(req *http.Request) (*http.Response, error) {
	if b.key != "" {
		req.Header.Set("Authorization", "Bearer "+b.key)
	}
	resp, err := b.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(strings.NewReader(string(body)))
		b.status.code, b.status.body = resp.StatusCode, strings.TrimSpace(string(body))
	}
	return resp, nil
}
