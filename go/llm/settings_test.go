package llm_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

var _ = Describe("Settings", func() {
	BeforeEach(func() {
		GinkgoT().Setenv("HOME", GinkgoT().TempDir())
		GinkgoT().Setenv("XDG_CONFIG_HOME", "")
		for _, name := range []string{"LLM_HOST", "LLAMA_API_KEY", "COMFYUI_API_HOST", "COMFYUI_MCP_KEY"} {
			GinkgoT().Setenv(name, "")
		}
	})

	It("gives an app the host and key cllm saved, and says they came from the file", func() {
		Expect(llm.SaveSettings(func(s *llm.Saved) { s.Host, s.Key = "llm.example.test", "sk-file" })).To(Succeed())

		settings, err := llm.LoadSettings()

		Expect(err).NotTo(HaveOccurred())
		Expect(settings.Host).To(Equal(llm.Setting{Value: "llm.example.test", Source: "file"}))
		Expect(settings.Key).To(Equal(llm.Setting{Value: "sk-file", Source: "file"}))
		Expect(settings.BaseURL()).To(Equal("https://llm.example.test"))
	})

	It("lets the environment win over the file, one setting at a time", func() {
		Expect(llm.SaveSettings(func(s *llm.Saved) { s.Host, s.Key = "file.example.test", "sk-file" })).To(Succeed())
		GinkgoT().Setenv("LLM_HOST", "env.example.test")

		settings, err := llm.LoadSettings()

		Expect(err).NotTo(HaveOccurred())
		Expect(settings.Host).To(Equal(llm.Setting{Value: "env.example.test", Source: "env"}))
		Expect(settings.Key).To(Equal(llm.Setting{Value: "sk-file", Source: "file"}))
	})

	It("keeps a URL's scheme and drops a trailing slash, so a local server works too", func() {
		GinkgoT().Setenv("LLM_HOST", "http://127.0.0.1:8080/")

		settings, err := llm.LoadSettings()

		Expect(err).NotTo(HaveOccurred())
		Expect(settings.BaseURL()).To(Equal("http://127.0.0.1:8080"))
	})

	It("carries the ComfyUI host and key the same way", func() {
		Expect(llm.SaveSettings(func(s *llm.Saved) { s.ComfyUIHost = "comfy.example.test" })).To(Succeed())
		GinkgoT().Setenv("COMFYUI_MCP_KEY", "mcp-env")

		settings, err := llm.LoadSettings()

		Expect(err).NotTo(HaveOccurred())
		Expect(settings.ComfyUIHost).To(Equal(llm.Setting{Value: "comfy.example.test", Source: "file"}))
		Expect(settings.ComfyUIKey).To(Equal(llm.Setting{Value: "mcp-env", Source: "env"}))
	})

	It("writes the file for the user alone, under XDG_CONFIG_HOME when set", func() {
		dir := GinkgoT().TempDir()
		GinkgoT().Setenv("XDG_CONFIG_HOME", dir)

		Expect(llm.SaveSettings(func(s *llm.Saved) { s.Key = "sk-secret" })).To(Succeed())

		info, err := os.Stat(filepath.Join(dir, "cllm", "config.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
	})

	It("says so when there is nowhere to keep the file", func() {
		GinkgoT().Setenv("HOME", "")

		_, err := llm.LoadSettings()
		Expect(err).To(MatchError(ContainSubstring("$HOME")))

		err = llm.SaveSettings(func(s *llm.Saved) { s.Host = "x" })
		Expect(err).To(MatchError(ContainSubstring("$HOME")))
	})

	It("refuses a file it cannot open", func() {
		Expect(os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".config", "cllm", "config.yaml"), 0o700)).To(Succeed())

		_, err := llm.LoadSettings()

		Expect(err).To(MatchError(ContainSubstring("config.yaml")))
	})

	It("refuses a file it cannot read as settings", func() {
		path := filepath.Join(os.Getenv("HOME"), ".config", "cllm", "config.yaml")
		Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
		Expect(os.WriteFile(path, []byte("host: [not"), 0o600)).To(Succeed())

		_, err := llm.LoadSettings()

		Expect(err).To(MatchError(ContainSubstring("config.yaml")))
	})
})
