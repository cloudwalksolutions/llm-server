package llm_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

type toolCall struct {
	name string
	args map[string]any
}

type fakeComfy struct {
	mu      sync.Mutex
	calls   []toolCall
	answers []*mcp.CallToolResult
	header  string
}

func rendered(mime string, data []byte) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: "It is shown to the user above your reply."}},
		Meta:    mcp.Meta{"image": map[string]any{"mimeType": mime, "data": base64.StdEncoding.EncodeToString(data)}},
	}
}

func pending(job string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `It is still rendering. Call get_job with job_id "` + job + `" to get it.`}}}
}

func serveComfy(key string, answers ...*mcp.CallToolResult) (*fakeComfy, string) {
	fake := &fakeComfy{answers: answers}
	server := mcp.NewServer(&mcp.Implementation{Name: "comfyui", Version: "test"}, nil)
	for _, name := range []string{"generate", "video", "get_job"} {
		server.AddTool(&mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			_ = json.Unmarshal(req.Params.Arguments, &args)
			fake.mu.Lock()
			defer fake.mu.Unlock()
			fake.calls = append(fake.calls, toolCall{name: req.Params.Name, args: args})
			answer := fake.answers[0]
			fake.answers = fake.answers[1:]
			if answer == nil {
				return nil, errors.New("the fake fell over")
			}
			return answer, nil
		})
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.header = r.Header.Get("Authorization")
		if r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, "who are you", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	DeferCleanup(httpServer.Close)
	return fake, httpServer.URL + "/mcp"
}

var _ = Describe("Comfy: pictures and clips from the ComfyUI MCP server", func() {
	picture := []byte{0x89, 'P', 'N', 'G'}

	It("generates a picture and returns its bytes and type", func() {
		fake, endpoint := serveComfy("mcp-key", rendered("image/png", picture))
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "mcp-key"})

		media, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "a pelican", Width: 640, Height: 480})

		Expect(err).NotTo(HaveOccurred())
		Expect(media).To(Equal(&llm.Media{MIME: "image/png", Data: picture}))
		Expect(fake.calls).To(Equal([]toolCall{{name: "generate", args: map[string]any{"prompt": "a pelican", "width": 640.0, "height": 480.0}}}))
		Expect(fake.header).To(Equal("Bearer mcp-key"))
	})

	It("leaves the size to the server when none is asked for", func() {
		fake, endpoint := serveComfy("mcp-key", rendered("image/png", picture))
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "mcp-key"})

		_, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "a pelican"})

		Expect(err).NotTo(HaveOccurred())
		Expect(fake.calls[0].args).To(Equal(map[string]any{"prompt": "a pelican"}))
	})

	It("waits for a clip that is still rendering by asking for its job until it is done", func() {
		clip := []byte("not really an mp4")
		fake, endpoint := serveComfy("mcp-key", pending("job-7"), pending("job-7"), rendered("video/mp4", clip))
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "mcp-key"})

		media, err := comfy.Video(context.Background(), llm.VideoRequest{Prompt: "waves", Seconds: 1, Resolution: "720p"})

		Expect(err).NotTo(HaveOccurred())
		Expect(media).To(Equal(&llm.Media{MIME: "video/mp4", Data: clip}))
		Expect(fake.calls).To(Equal([]toolCall{
			{name: "video", args: map[string]any{"prompt": "waves", "seconds": 1.0, "resolution": "720p"}},
			{name: "get_job", args: map[string]any{"job_id": "job-7"}},
			{name: "get_job", args: map[string]any{"job_id": "job-7"}},
		}))
	})

	It("gives up on a clip when the context ends", func() {
		_, endpoint := serveComfy("mcp-key", pending("job-7"), pending("job-7"), pending("job-7"), pending("job-7"))
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "mcp-key"})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := comfy.Video(ctx, llm.VideoRequest{Prompt: "waves"})

		Expect(err).To(MatchError(ContainSubstring("context canceled")))
	})

	It("surfaces the server's words when a tool fails", func() {
		_, endpoint := serveComfy("mcp-key", &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "ComfyUI is down"}}})
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "mcp-key"})

		_, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "x"})

		Expect(err).To(MatchError("comfyui: ComfyUI is down"))
	})

	It("surfaces an answer that is neither a picture nor a job", func() {
		_, endpoint := serveComfy("mcp-key", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "I made nothing"}}})
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "mcp-key"})

		_, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "x"})

		Expect(err).To(MatchError("comfyui answered with neither a picture nor a job: I made nothing"))
	})

	It("surfaces a picture it cannot decode as no picture", func() {
		broken := rendered("image/png", nil)
		broken.Meta["image"].(map[string]any)["data"] = "not base64!"
		_, endpoint := serveComfy("mcp-key", broken)
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "mcp-key"})

		_, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "x"})

		Expect(err).To(MatchError(ContainSubstring("neither a picture nor a job")))
	})

	It("surfaces a call the server could not handle", func() {
		_, endpoint := serveComfy("mcp-key", nil)
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "mcp-key"})

		_, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "x"})

		Expect(err).To(MatchError(ContainSubstring("comfyui request failed")))
	})

	It("surfaces a refused key as a status error", func() {
		_, endpoint := serveComfy("mcp-key")
		comfy := llm.NewComfy(llm.ComfyConfig{Endpoint: endpoint, APIKey: "wrong"})

		_, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "x"})

		Expect(errors.Is(err, llm.ErrUnauthorized)).To(BeTrue(), err.Error())
	})
})

var _ = Describe("DefaultComfyConfig and OpenComfy", func() {
	BeforeEach(func() {
		GinkgoT().Setenv("HOME", GinkgoT().TempDir())
		GinkgoT().Setenv("XDG_CONFIG_HOME", "")
		GinkgoT().Setenv("COMFYUI_API_HOST", "")
		GinkgoT().Setenv("COMFYUI_MCP_KEY", "")
	})

	It("takes the ComfyUI host and key from the environment, pointing at its /mcp endpoint", func() {
		GinkgoT().Setenv("COMFYUI_API_HOST", "comfy.example.test")
		GinkgoT().Setenv("COMFYUI_MCP_KEY", "mcp-env")

		cfg, err := llm.DefaultComfyConfig()

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg).To(Equal(llm.ComfyConfig{Endpoint: "https://comfy.example.test/mcp", APIKey: "mcp-env"}))
	})

	It("falls back to comfyui_host and comfyui_key in the config file", func() {
		path := filepath.Join(os.Getenv("HOME"), ".config", "cllm", "config.yaml")
		Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
		Expect(os.WriteFile(path, []byte("comfyui_host: http://127.0.0.1:8188\ncomfyui_key: mcp-file\n"), 0o600)).To(Succeed())

		cfg, err := llm.DefaultComfyConfig()

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg).To(Equal(llm.ComfyConfig{Endpoint: "http://127.0.0.1:8188/mcp", APIKey: "mcp-file"}))
	})

	It("refuses to open without a ComfyUI, and says where one goes", func() {
		_, err := llm.OpenComfy()
		Expect(err).To(MatchError("no ComfyUI configured: set COMFYUI_API_HOST, or comfyui_host in ~/.config/cllm/config.yaml"))

		GinkgoT().Setenv("HOME", "")
		_, err = llm.OpenComfy()
		Expect(err).To(MatchError(ContainSubstring("$HOME")))
	})

	It("opens a client from the environment alone", func() {
		_, endpoint := serveComfy("mcp-env", rendered("image/png", []byte{1}))
		GinkgoT().Setenv("COMFYUI_API_HOST", endpoint[:len(endpoint)-len("/mcp")])
		GinkgoT().Setenv("COMFYUI_MCP_KEY", "mcp-env")

		comfy, err := llm.OpenComfy()
		Expect(err).NotTo(HaveOccurred())
		media, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "x"})

		Expect(err).NotTo(HaveOccurred())
		Expect(media.Data).To(Equal([]byte{1}))
	})
})
