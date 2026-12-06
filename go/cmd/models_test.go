package cmd_test

import (
	"bytes"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

var _ = Describe("cllm models", func() {
	It("lists the models the server routes to, one per line", func() {
		serving(&fakeRouter{key: "secret", models: []string{"qwen3.6-35b-a3b", "gpt-oss-120b"}})
		var out, errs bytes.Buffer
		Expect(cmd.Run([]string{"models"}, nil, &out, &errs, "dev")).To(Succeed())
		Expect(out.String()).To(Equal("qwen3.6-35b-a3b\ngpt-oss-120b\n"))
		Expect(errs.String()).To(BeEmpty())
	})

	It("lists them as a JSON array with --json", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a", "b"}})
		var out, errs bytes.Buffer
		Expect(cmd.Run([]string{"models", "--json"}, nil, &out, &errs, "dev")).To(Succeed())
		Expect(out.String()).To(MatchJSON(`["a","b"]`))
	})

	It("exits 4 and says how to set the key when the server refuses it", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		GinkgoT().Setenv("LLAMA_API_KEY", "wrong")
		var out, errs bytes.Buffer
		err := cmd.Run([]string{"models"}, nil, &out, &errs, "dev")
		Expect(err).To(MatchError(ContainSubstring("refused the key")))
		Expect(err).To(MatchError(ContainSubstring("cllm config set key")))
		Expect(cmd.ExitCode(err)).To(Equal(4))
		Expect(out.String()).To(BeEmpty())
	})

	It("exits 5 when the server cannot be reached", func() {
		GinkgoT().Setenv("LLM_HOST", "http://127.0.0.1:1")
		var out, errs bytes.Buffer
		err := cmd.Run([]string{"models", "--retries", "0"}, nil, &out, &errs, "dev")
		Expect(err).To(HaveOccurred())
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 5 and quotes the server when it fails", func() {
		serving(&fakeRouter{key: "secret", broken: true})
		_, _, err := run("models", "--retries", "0")
		Expect(err).To(MatchError(ContainSubstring("500")))
		Expect(err).To(MatchError(ContainSubstring("the router is on fire")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 5 when the model list is not what a router sends", func() {
		serving(&fakeRouter{key: "secret", truncated: true})
		_, _, err := run("models")
		Expect(err).To(HaveOccurred())
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 5 when the model list is not JSON", func() {
		serving(&fakeRouter{key: "secret", garbage: true})
		_, _, err := run("models")
		Expect(err).To(MatchError(ContainSubstring("llama.cpp request failed")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 5 when the host is not a URL", func() {
		_, _, err := run("models", "--host", "http://bad host")
		Expect(err).To(HaveOccurred())
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("fails before asking when the config cannot be read", func() {
		GinkgoT().Setenv("HOME", "")
		_, _, err := run("models")
		Expect(err).To(MatchError(ContainSubstring("$HOME")))
	})

	It("says how to name the server when none is configured", func() {
		var out, errs bytes.Buffer
		err := cmd.Run([]string{"models"}, nil, &out, &errs, "dev")
		Expect(err).To(MatchError(ContainSubstring("no server configured")))
		Expect(err).To(MatchError(ContainSubstring("--host")))
		Expect(err).To(MatchError(ContainSubstring("LLM_HOST")))
		Expect(err).To(MatchError(ContainSubstring("cllm config set host")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
		Expect(out.String()).To(BeEmpty())
	})
})
