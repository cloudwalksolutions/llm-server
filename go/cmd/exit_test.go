package cmd_test

import (
	"bytes"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

var _ = Describe("exit codes", func() {
	It("are 0 for success", func() {
		Expect(cmd.ExitCode(nil)).To(Equal(0))
	})

	It("are 2 for a flag cllm does not have", func() {
		var out, errs bytes.Buffer
		err := cmd.Run([]string{"--bogus"}, nil, &out, &errs, "dev")
		Expect(err).To(MatchError(ContainSubstring("unknown flag: --bogus")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
		Expect(out.String()).To(BeEmpty())
	})

	It("are 1 for anything unclassified", func() {
		Expect(cmd.ExitCode(errors.New("boom"))).To(Equal(1))
	})
})
