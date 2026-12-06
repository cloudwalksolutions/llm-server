package cmd_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

var _ = Describe("cllm health", func() {
	It("checks the router, then the key, then counts the models", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a", "b"}})
		out, errs, err := run("health")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("router  ok\nkey     ok\nmodels  2\n"))
		Expect(errs).To(BeEmpty())
		Expect(router.asked[0].URL.Path).To(Equal("/health"))
		Expect(router.asked[0].Header.Get("Authorization")).To(BeEmpty())
	})

	It("reports the same as JSON", func() {
		serving(&fakeRouter{key: "secret", models: []string{"a", "b"}})
		out, _, err := run("health", "--json")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(MatchJSON(`{"router":"ok","key":"ok","models":2}`))
	})

	It("exits 4 when the router is up but the key is refused", func() {
		serving(&fakeRouter{key: "secret"})
		GinkgoT().Setenv("LLAMA_API_KEY", "wrong")
		_, _, err := run("health")
		Expect(err).To(MatchError(ContainSubstring("refused the key")))
		Expect(cmd.ExitCode(err)).To(Equal(4))
	})

	It("needs a server to check", func() {
		_, _, err := run("health")
		Expect(err).To(MatchError(ContainSubstring("no server configured")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})

	It("exits 5 when the router is down", func() {
		GinkgoT().Setenv("LLM_HOST", "http://127.0.0.1:1")
		_, _, err := run("health")
		Expect(err).To(HaveOccurred())
		Expect(cmd.ExitCode(err)).To(Equal(5))
	})
})
