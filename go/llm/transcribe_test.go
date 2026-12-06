package llm_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/llm"
)

var _ = Describe("Transcribe", func() {
	var (
		server  *httptest.Server
		client  *llm.LlamaCpp
		heard   []byte
		named   string
		format  string
		header  string
		path    string
		speech  = []byte("RIFF not really a wave")
		whisper func(w http.ResponseWriter)
	)

	BeforeEach(func() {
		heard, named, format, header = nil, "", "", ""
		whisper = func(w http.ResponseWriter) { _, _ = io.WriteString(w, "Ask not what your country can do for you.\n") }
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.URL.Path).To(Equal("/v1/audio/transcriptions"))
			header = r.Header.Get("Authorization")
			file, fileHeader, err := r.FormFile("file")
			Expect(err).NotTo(HaveOccurred())
			heard, _ = io.ReadAll(file)
			named, format = fileHeader.Filename, r.FormValue("response_format")
			whisper(w)
		}))
		DeferCleanup(server.Close)
		client = llm.NewLlamaCpp(llm.LlamaCppConfig{BaseURL: server.URL, APIKey: "sk-test", MaxRetries: new(0)})
		path = filepath.Join(GinkgoT().TempDir(), "jfk.wav")
		Expect(os.WriteFile(path, speech, 0o600)).To(Succeed())
	})

	It("sends the recording with the key and returns what whisper heard, as text by default", func() {
		transcript, err := client.Transcribe(context.Background(), llm.TranscribeRequest{Path: path})

		Expect(err).NotTo(HaveOccurred())
		Expect(transcript.Text).To(Equal("Ask not what your country can do for you.\n"))
		Expect(transcript.Body).To(Equal(transcript.Text))
		Expect(heard).To(Equal(speech))
		Expect(named).To(Equal("jfk.wav"))
		Expect(format).To(Equal("text"))
		Expect(header).To(Equal("Bearer sk-test"))
	})

	It("asks for another format and keeps the body verbatim beside the text", func() {
		whisper = func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"text":"Ask not.","segments":[{"start":0,"end":1.5,"text":"Ask not."}]}`)
		}

		transcript, err := client.Transcribe(context.Background(), llm.TranscribeRequest{Path: path, Format: "verbose_json"})

		Expect(err).NotTo(HaveOccurred())
		Expect(format).To(Equal("verbose_json"))
		Expect(transcript.Text).To(Equal("Ask not."))
		Expect(transcript.Body).To(MatchJSON(`{"text":"Ask not.","segments":[{"start":0,"end":1.5,"text":"Ask not."}]}`))
	})

	It("refuses a format whisper does not offer, before sending anything", func() {
		_, err := client.Transcribe(context.Background(), llm.TranscribeRequest{Path: path, Format: "mp3"})

		Expect(err).To(MatchError(`format is text, json, srt, vtt or verbose_json, not "mp3"`))
		Expect(heard).To(BeNil())
	})

	It("surfaces a recording it cannot read", func() {
		_, err := client.Transcribe(context.Background(), llm.TranscribeRequest{Path: "/nowhere/talk.wav"})

		Expect(err).To(MatchError(ContainSubstring("/nowhere/talk.wav")))
	})

	It("surfaces a refused key as a status error", func() {
		whisper = func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) }

		_, err := client.Transcribe(context.Background(), llm.TranscribeRequest{Path: path})

		Expect(errors.Is(err, llm.ErrUnauthorized)).To(BeTrue(), err.Error())
	})
})
