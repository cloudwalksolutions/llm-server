package cmd_test

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

func pictureFile(name string) (string, []byte) {
	var encoded bytes.Buffer
	Expect(png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1)))).To(Succeed())
	path := filepath.Join(GinkgoT().TempDir(), name)
	Expect(os.WriteFile(path, encoded.Bytes(), 0o600)).To(Succeed())
	return path, encoded.Bytes()
}

var _ = Describe("cllm -a <image>", func() {
	It("sends the picture as a data URL beside the prompt", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		path, picture := pictureFile("sign.png")
		out, _, err := run("-a", path, "what does the sign say")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("Hello world\n"))

		message := router.chats[0]["messages"].([]any)[0].(map[string]any)
		parts := message["content"].([]any)
		Expect(parts[0]).To(Equal(map[string]any{"type": "text", "text": "what does the sign say"}))
		url := parts[1].(map[string]any)["image_url"].(map[string]any)["url"].(string)
		Expect(url).To(HavePrefix("data:image/png;base64,"))
		sent, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/png;base64,"))
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(Equal(picture))
	})

	It("attaches every picture given, in order", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		first, _ := pictureFile("one.jpg")
		second, _ := pictureFile("two.webp")
		_, _, err := run("-a", first, "-a", second, "which is brighter")
		Expect(err).NotTo(HaveOccurred())

		parts := router.chats[0]["messages"].([]any)[0].(map[string]any)["content"].([]any)
		Expect(parts).To(HaveLen(3))
		Expect(parts[1].(map[string]any)["image_url"].(map[string]any)["url"]).To(HavePrefix("data:image/jpeg;base64,"))
		Expect(parts[2].(map[string]any)["image_url"].(map[string]any)["url"]).To(HavePrefix("data:image/webp;base64,"))
	})

	It("exits 5 with the server's words when the model cannot see", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: func(w http.ResponseWriter, _ map[string]any) {
			http.Error(w, `{"error":{"message":"image input is not supported - hint: if this is a model with multimodal capability, make sure to use a projector (mmproj)","type":"server_error"}}`, http.StatusInternalServerError)
		}})
		path, _ := pictureFile("sign.png")
		_, _, err := run("--retries", "0", "-a", path, "what does the sign say")
		Expect(err).To(MatchError(ContainSubstring("image input is not supported")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 2 when a picture cannot be read", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		_, _, err := run("-a", "/nowhere/sign.png", "what does the sign say")
		Expect(err).To(MatchError(ContainSubstring("/nowhere/sign.png")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})

	It("refuses a file type the server would not decode", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		path, _ := pictureFile("scan.bmp")
		_, _, err := run("-a", path, "read this")
		Expect(err).To(MatchError(ContainSubstring("scan.bmp")))
		Expect(err).To(MatchError(ContainSubstring("png, jpg, jpeg, webp or gif")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})
})
