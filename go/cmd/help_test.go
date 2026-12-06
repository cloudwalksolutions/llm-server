package cmd_test

import (
	"bytes"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

var _ = Describe("cllm --version", func() {
	It("tells you which release you are running", func() {
		var out, errs bytes.Buffer
		err := cmd.Run([]string{"--version"}, nil, &out, &errs, "v0.1.7 (commit abc1234, built 2026-11-09)")
		Expect(err).NotTo(HaveOccurred())
		Expect(out.String()).To(Equal("cllm version v0.1.7 (commit abc1234, built 2026-11-09)\n"))
		Expect(errs.String()).To(BeEmpty())
	})
})
