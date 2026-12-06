package cmd_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestCmd(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "cllm Suite")
}

var _ = BeforeEach(func() {
	GinkgoT().Setenv("HOME", GinkgoT().TempDir())
	GinkgoT().Setenv("XDG_CONFIG_HOME", "")
	for _, name := range []string{"LLM_HOST", "LLAMA_API_KEY", "COMFYUI_API_HOST", "COMFYUI_MCP_KEY"} {
		GinkgoT().Setenv(name, "")
	}
})
