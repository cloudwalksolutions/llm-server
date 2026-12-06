package llm_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

var _ = Describe("DefaultConfig and Open", func() {
	var home string

	saveFile := func(text string) {
		path := filepath.Join(home, ".config", "cllm", "config.yaml")
		Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
		Expect(os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
	}

	BeforeEach(func() {
		home = GinkgoT().TempDir()
		GinkgoT().Setenv("HOME", home)
		GinkgoT().Setenv("XDG_CONFIG_HOME", "")
		GinkgoT().Setenv("LLM_HOST", "")
		GinkgoT().Setenv("LLAMA_API_KEY", "")
	})

	It("takes the host and key from the environment, as every SDK does", func() {
		GinkgoT().Setenv("LLM_HOST", "env.example.test")
		GinkgoT().Setenv("LLAMA_API_KEY", "sk-env")

		cfg, err := llm.DefaultConfig()

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg).To(Equal(llm.LlamaCppConfig{BaseURL: "https://env.example.test", APIKey: "sk-env"}))
	})

	It("falls back to ~/.config/cllm/config.yaml, one setting at a time", func() {
		saveFile("host: file.example.test\nkey: sk-file\n")
		GinkgoT().Setenv("LLAMA_API_KEY", "sk-env")

		cfg, err := llm.DefaultConfig()

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg).To(Equal(llm.LlamaCppConfig{BaseURL: "https://file.example.test", APIKey: "sk-env"}))
	})

	It("reads the file under XDG_CONFIG_HOME when that is set", func() {
		dir := GinkgoT().TempDir()
		GinkgoT().Setenv("XDG_CONFIG_HOME", dir)
		Expect(os.MkdirAll(filepath.Join(dir, "cllm"), 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "cllm", "config.yaml"), []byte("host: xdg.example.test\n"), 0o600)).To(Succeed())

		cfg, err := llm.DefaultConfig()

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg.BaseURL).To(Equal("https://xdg.example.test"))
	})

	It("keeps a URL's scheme and drops a trailing slash, so a local server works too", func() {
		GinkgoT().Setenv("LLM_HOST", "http://127.0.0.1:8080/")

		cfg, err := llm.DefaultConfig()

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg.BaseURL).To(Equal("http://127.0.0.1:8080"))
	})

	It("leaves the config empty when nothing is set, without an error", func() {
		cfg, err := llm.DefaultConfig()

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg).To(Equal(llm.LlamaCppConfig{}))
	})

	It("says so when the file cannot be located or read as config", func() {
		GinkgoT().Setenv("HOME", "")
		_, err := llm.DefaultConfig()
		Expect(err).To(MatchError(ContainSubstring("$HOME")))

		GinkgoT().Setenv("HOME", home)
		saveFile("host: [not")
		_, err = llm.DefaultConfig()
		Expect(err).To(MatchError(ContainSubstring("config.yaml")))

		Expect(os.Remove(filepath.Join(home, ".config", "cllm", "config.yaml"))).To(Succeed())
		Expect(os.Mkdir(filepath.Join(home, ".config", "cllm", "config.yaml"), 0o700)).To(Succeed())
		_, err = llm.DefaultConfig()
		Expect(err).To(MatchError(ContainSubstring("config.yaml")))
	})

	It("opens the client an app needs from the environment alone", func() {
		var header string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header = r.Header.Get("Authorization")
			writeOpenAIResponse(w, "Hi")
		}))
		DeferCleanup(server.Close)
		GinkgoT().Setenv("LLM_HOST", server.URL)
		GinkgoT().Setenv("LLAMA_API_KEY", "sk-env")

		client, err := llm.Open()
		Expect(err).NotTo(HaveOccurred())
		res, err := client.Generate(context.Background(), llm.Request{Prompt: "Hello"})

		Expect(err).NotTo(HaveOccurred())
		Expect(res.Text).To(Equal("Hi"))
		Expect(header).To(Equal("Bearer sk-env"))
	})

	It("refuses to open without a server, and says where one goes", func() {
		_, err := llm.Open()
		Expect(err).To(MatchError("no server configured: set LLM_HOST, or host in ~/.config/cllm/config.yaml"))

		GinkgoT().Setenv("HOME", "")
		_, err = llm.Open()
		Expect(err).To(MatchError(ContainSubstring("$HOME")))
	})
})
