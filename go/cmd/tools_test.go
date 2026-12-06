package cmd_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

const weatherTools = `[{"type":"function","function":{"name":"get_weather","description":"Weather now","parameters":{"type":"object","properties":{"location":{"type":"string","enum":["Chicago","Paris"]}},"required":["location"]}}}]`

func toolsFile(text string) string {
	path := filepath.Join(GinkgoT().TempDir(), "tools.json")
	Expect(os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
	return path
}

var _ = Describe("cllm --tools", func() {
	It("sends the file's tools untouched and prints the calls the model makes, as JSON on stdout", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: callingWeather})
		out, errs, err := run("--tools", toolsFile(weatherTools), "what is the weather in chicago")
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())
		Expect(out).To(MatchJSON(`[{"id":"call_123","name":"get_weather","arguments":{"location":"Chicago"}}]`))

		sent, _ := json.Marshal(router.chats[0]["tools"])
		Expect(sent).To(MatchJSON(weatherTools))
	})

	It("prints an empty array and puts the prose on stderr when the model answers in words instead", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		out, errs, err := run("--tools", toolsFile(weatherTools), "hello")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(MatchJSON(`[]`))
		Expect(errs).To(Equal("Hello world\n"))
	})

	It("reads the calls from an unstreamed answer too", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: func(w http.ResponseWriter, _ map[string]any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{
				"role":       "assistant",
				"tool_calls": []any{map[string]any{"id": "call_9", "type": "function", "function": map[string]any{"name": "get_weather", "arguments": `{"location":"Paris"}`}}},
			}, "finish_reason": "tool_calls"}}})
		}})
		out, _, err := run("--tools", toolsFile(weatherTools), "--no-stream", "weather in paris")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(MatchJSON(`[{"id":"call_9","name":"get_weather","arguments":{"location":"Paris"}}]`))
	})

	It("includes the calls in the --json object", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: callingWeather})
		out, _, err := run("--tools", toolsFile(weatherTools), "--json", "weather")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(MatchJSON(`{"content":"","reasoning":"","tool_calls":[{"id":"call_123","name":"get_weather","arguments":{"location":"Chicago"}}],
			"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7},"timings":{"prompt_n":5,"predicted_n":2,"predicted_per_second":40.5}}`))
	})

	It("exits 5 when the model's arguments are not JSON", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}, chat: callingBadly})
		_, _, err := run("--tools", toolsFile(weatherTools), "weather")
		Expect(err).To(MatchError(ContainSubstring("called get_weather with arguments that are not JSON")))
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})

	It("exits 2 when the tools file is not a JSON array of tools", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		_, _, err := run("--tools", toolsFile("not tools"), "weather")
		Expect(err).To(MatchError(ContainSubstring("not a JSON array of OpenAI tools")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})

	It("exits 2 when the tools file cannot be read", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a"}})
		_, _, err := run("--tools", "/nowhere/tools.json", "weather")
		Expect(err).To(MatchError(ContainSubstring("/nowhere/tools.json")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})
})
