package cmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

func TestCmd(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "cllm skill")
}

var _ = Describe("the cllm skill", func() {
	It("tells an agent only commands and flags cllm has", func() {
		text, err := os.ReadFile("../internal/skills/files/cllm/SKILL.md")
		Expect(err).NotTo(HaveOccurred())
		command := regexp.MustCompile("(?m)(?:`|^)cllm ([^`|\n]*)")
		lines := command.FindAllStringSubmatch(string(text), -1)
		Expect(lines).NotTo(BeEmpty())
		for _, line := range lines {
			args := append(strings.Fields(line[1]), "--help")
			Expect(cmd.Run(args, nil, &bytes.Buffer{}, &bytes.Buffer{}, "dev")).To(Succeed(), "cllm %s", line[1])
		}
	})
})

var _ = Describe("cllm skills install", func() {
	var home string
	var out, errs *bytes.Buffer

	BeforeEach(func() {
		home = GinkgoT().TempDir()
		GinkgoT().Setenv("HOME", home)
		out, errs = &bytes.Buffer{}, &bytes.Buffer{}
	})

	install := func() error { return cmd.Run([]string{"skills", "install"}, nil, out, errs, "dev") }

	It("says which coding agents it looks for when it finds none", func() {
		Expect(install()).To(MatchError(SatisfyAll(ContainSubstring("~/.claude"), ContainSubstring("~/.pi"))))
	})

	It("gives Claude Code and pi the skill, naming where it went", func() {
		Expect(os.Mkdir(filepath.Join(home, ".claude"), 0o700)).To(Succeed())
		Expect(os.Mkdir(filepath.Join(home, ".pi"), 0o700)).To(Succeed())

		Expect(install()).To(Succeed())

		claude := filepath.Join(home, ".claude", "skills", "cllm")
		pi := filepath.Join(home, ".agents", "skills", "cllm")
		Expect(filepath.Join(claude, "SKILL.md")).To(BeAnExistingFile())
		Expect(filepath.Join(pi, "SKILL.md")).To(BeAnExistingFile())
		Expect(out.String()).To(Equal(claude + "\n" + pi + "\n"))
	})

	It("replaces an older copy instead of leaving stale files beside it", func() {
		Expect(os.Mkdir(filepath.Join(home, ".claude"), 0o700)).To(Succeed())
		stale := filepath.Join(home, ".claude", "skills", "cllm", "old.md")
		Expect(os.MkdirAll(filepath.Dir(stale), 0o700)).To(Succeed())
		Expect(os.WriteFile(stale, []byte("old"), 0o600)).To(Succeed())

		Expect(install()).To(Succeed())

		Expect(stale).NotTo(BeAnExistingFile())
	})
})
