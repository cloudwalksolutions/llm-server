package llm_test

import (
	"context"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

var _ = Describe("Comfy against the live ComfyUI", func() {
	BeforeEach(func() {
		if os.Getenv("COMFYUI_MCP_KEY") == "" {
			Skip("COMFYUI_MCP_KEY not set")
		}
	})

	It("generates a small picture through the MCP endpoint", func() {
		comfy, err := llm.OpenComfy()
		Expect(err).NotTo(HaveOccurred())

		media, err := comfy.Generate(context.Background(), llm.ImageRequest{Prompt: "a pelican on a pier", Width: 256, Height: 256})

		Expect(err).NotTo(HaveOccurred())
		Expect(media.MIME).To(Equal("image/png"))
		Expect(media.Data[:4]).To(Equal([]byte{0x89, 'P', 'N', 'G'}))
	})
})
