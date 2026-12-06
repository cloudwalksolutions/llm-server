package cmd_test

import (
	"bytes"
	"errors"
	"strings"
	"testing/iotest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

var _ = Describe("cllm <prompt>", func() {
	It("puts what is piped in before the argument, so the argument reads as the instruction", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		var out, errs bytes.Buffer
		err := cmd.Run([]string{"summarise this"}, strings.NewReader("notes\n"), &out, &errs, "dev")
		Expect(err).NotTo(HaveOccurred())
		Expect(router.chats[0]["messages"]).To(Equal([]any{map[string]any{"role": "user", "content": "notes\n\n\nsummarise this"}}))
	})

	It("takes the whole prompt from stdin when there is no argument", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		var out, errs bytes.Buffer
		err := cmd.Run(nil, strings.NewReader("just this"), &out, &errs, "dev")
		Expect(err).NotTo(HaveOccurred())
		Expect(router.chats[0]["messages"]).To(Equal([]any{map[string]any{"role": "user", "content": "just this"}}))
	})

	It("exits 3 and names the models the server does route when -m picks one it does not", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a", "b"}})
		out, _, err := run("-m", "x", "hello")
		Expect(err).To(MatchError("model not found: x; the server routes a, b"))
		Expect(cmd.ExitCode(err)).To(Equal(3))
		Expect(out).To(BeEmpty())
	})

	It("sends -s as the system message", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		_, _, err := run("-s", "Be terse.", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(router.chats[0]["messages"]).To(Equal([]any{
			map[string]any{"role": "system", "content": "Be terse."},
			map[string]any{"role": "user", "content": "hello"},
		}))
	})

	It("prints the same answer without streaming when asked", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		out, errs, err := run("--no-stream", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("Hello world\n"))
		Expect(errs).To(BeEmpty())
		Expect(router.chats[0]).NotTo(HaveKeyWithValue("stream", true))
		Expect(router.chats[0]).NotTo(HaveKey("stream_options"))
	})

	It("shows the model's reasoning dimmed on a terminal's stderr, never on stdout", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: thinking})
		GinkgoT().Setenv("CLLM_FORCE_TTY", "1")
		GinkgoT().Setenv("CLICOLOR_FORCE", "1")
		out, errs, err := run("-r", "low", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("42\n"))
		Expect(errs).To(Equal("\x1b[90mLet me \x1b[0m\x1b[90mthink.\x1b[0m\n"))
	})

	It("drops the reasoning when stderr is not a terminal", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: thinking})
		out, errs, err := run("-r", "low", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("42\n"))
		Expect(errs).To(BeEmpty())
	})

	It("turns thinking off when -r is left out, as the client package does for every app", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		_, _, err := run("hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(router.chats[0]).To(HaveKeyWithValue("chat_template_kwargs", map[string]any{"enable_thinking": false}))
	})

	It("retries a server that is still loading as many times as asked, then gives up", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}, flaky: 1})
		out, _, err := run("--retries", "1", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("Hello world\n"))
		Expect(router.chats).To(HaveLen(2))

		router.flaky = 1
		_, _, err = run("--retries", "0", "hello")
		Expect(err).To(MatchError(ContainSubstring("503")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
		Expect(router.chats).To(HaveLen(3))
	})

	It("prints one JSON object with --json: the answer, the reasoning, usage and the server's timings", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: thinking})
		out, errs, err := run("--json", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())
		Expect(out).To(MatchJSON(`{
			"content": "42",
			"reasoning": "Let me think.",
			"tool_calls": [],
			"usage": {"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			"timings": {"prompt_n": 5, "predicted_n": 2, "predicted_per_second": 40.5}
		}`))
	})

	It("sends -r low|medium|high as the reasoning effort", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		_, _, err := run("-r", "high", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(router.chats[0]).To(HaveKeyWithValue("reasoning_effort", "high"))
		Expect(router.chats[0]).NotTo(HaveKey("chat_template_kwargs"))
	})

	It("turns thinking off with -r off, the way each model family understands", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a", "gpt-oss-120b"}})
		_, _, err := run("-r", "off", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(router.chats[0]).To(HaveKeyWithValue("chat_template_kwargs", map[string]any{"enable_thinking": false}))
		Expect(router.chats[0]).NotTo(HaveKey("reasoning_effort"))

		_, _, err = run("-r", "off", "-m", "gpt-oss-120b", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(router.chats[1]).To(HaveKeyWithValue("reasoning_effort", "low"))
		Expect(router.chats[1]).NotTo(HaveKey("chat_template_kwargs"))
	})

	It("refuses a reasoning level it does not know", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		_, _, err := run("-r", "loud", "hello")
		Expect(err).To(MatchError("reasoning is off, low, medium or high, not \"loud\""))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})

	It("exits 5 when the stream is cut, leaving what arrived on stdout", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: cutOff})
		out, _, err := run("hello")
		Expect(err).To(MatchError(ContainSubstring("stream")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
		Expect(out).To(Equal("Hello"))
	})

	It("exits 5 when the answer stops before its declared length", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: cutShort})
		out, _, err := run("hello")
		Expect(err).To(MatchError(ContainSubstring("stream")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
		Expect(out).To(Equal("Hello"))
	})

	It("exits 5 when the server closes the stream without finishing the answer", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: endsEarly})
		out, _, err := run("hello")
		Expect(err).To(MatchError("llama.cpp stream ended before the answer was complete"))
		Expect(cmd.ExitCode(err)).To(Equal(5))
		Expect(out).To(Equal("Hello"))
	})

	It("exits 5 when the server's error is itself cut short", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: failingShort})
		_, _, err := run("--retries", "0", "hello")
		Expect(err).To(HaveOccurred())
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 5 when an unstreamed answer is not JSON", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: notJSON})
		_, _, err := run("--no-stream", "hello")
		Expect(err).To(MatchError(ContainSubstring("llama.cpp request failed")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 5 when a streamed line cannot be parsed, keeping what arrived on stdout", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: withJunk})
		_, _, err := run("hello")
		Expect(err).To(MatchError(ContainSubstring("llama.cpp stream failed")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 5 when the server refuses the model and cannot list them either", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, garbage: true})
		_, _, err := run("-m", "x", "hello")
		Expect(err).To(MatchError(ContainSubstring("llama.cpp request failed")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 5 when the host is not a URL", func() {
		GinkgoT().Setenv("LLM_HOST", "ht tp://x")
		_, _, err := run("hello")
		Expect(err).To(HaveOccurred())
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("says how to name the server when none is configured", func() {
		_, _, err := run("hello")
		Expect(err).To(MatchError(ContainSubstring("no server configured")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})

	It("reports stdin that cannot be read", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		var out, errs bytes.Buffer
		err := cmd.Run([]string{"hello"}, iotest.ErrReader(errors.New("the pipe broke")), &out, &errs, "dev")
		Expect(err).To(MatchError("the pipe broke"))
	})

	It("shows the reasoning plain when NO_COLOR is set", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: thinking})
		GinkgoT().Setenv("CLLM_FORCE_TTY", "1")
		GinkgoT().Setenv("NO_COLOR", "1")
		out, errs, err := run("-r", "low", "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("42\n"))
		Expect(errs).To(Equal("Let me think.\n"))
	})

	It("exits 5 and quotes the server when it fails", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, broken: true})
		_, _, err := run("--retries", "0", "hello")
		Expect(err).To(MatchError(ContainSubstring("the router is on fire")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("asks for a prompt when given none", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		_, _, err := run()
		Expect(err).To(MatchError(ContainSubstring("give a prompt as arguments or on stdin")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})

	It("streams the answer to stdout and asks the server's default model", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		out, errs, err := run("hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("Hello world\n"))
		Expect(errs).To(BeEmpty())

		Expect(router.chats).To(HaveLen(1))
		Expect(router.chats[0]).To(HaveKeyWithValue("stream", true))
		Expect(router.chats[0]).NotTo(HaveKey("model"))
		Expect(router.chats[0]["messages"]).To(Equal([]any{map[string]any{"role": "user", "content": "hello"}}))
	})
})
