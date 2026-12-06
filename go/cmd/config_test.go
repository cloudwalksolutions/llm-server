package cmd_test

import (
	"bytes"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/cloudwalksolutions/llm-server/go/cmd"
)

func run(args ...string) (string, string, error) {
	var out, errs bytes.Buffer
	err := cmd.Run(args, nil, &out, &errs, "dev")
	return out.String(), errs.String(), err
}

var _ = Describe("cllm config show", func() {
	It("shows each setting with its source, the flag over the env over the file, and never a whole key", func() {
		_, _, err := run("config", "set", "host", "file.example.test")
		Expect(err).NotTo(HaveOccurred())
		_, _, err = run("config", "set", "key", "filekey-0123456789")
		Expect(err).NotTo(HaveOccurred())

		out, _, err := run("config", "show")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("host: https://file.example.test (file)\nkey: file… (file)\n"))

		GinkgoT().Setenv("LLM_HOST", "http://env.example.test:8080/")
		GinkgoT().Setenv("LLAMA_API_KEY", "envkey-0123456789")
		out, _, err = run("config", "show")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("host: http://env.example.test:8080 (env)\nkey: envk… (env)\n"))

		out, _, err = run("config", "show", "--host", "flag.example.test")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("host: https://flag.example.test (flag)\nkey: envk… (env)\n"))
	})

	It("refuses to guess where the config is when $HOME is empty", func() {
		GinkgoT().Setenv("HOME", "")
		_, _, err := run("config", "show")
		Expect(err).To(MatchError(ContainSubstring("$HOME")))
	})

	It("keeps the config under $XDG_CONFIG_HOME when that is set", func() {
		xdg := GinkgoT().TempDir()
		GinkgoT().Setenv("XDG_CONFIG_HOME", xdg)
		_, _, err := run("config", "set", "host", "xdg.example.test")
		Expect(err).NotTo(HaveOccurred())
		Expect(filepath.Join(xdg, "cllm", "config.yaml")).To(BeARegularFile())
	})

	It("names the settings it knows when asked for another", func() {
		_, _, err := run("config", "set", "colour", "blue")
		Expect(err).To(MatchError(ContainSubstring("host or key")))
		Expect(cmd.ExitCode(err)).To(Equal(2))
	})

	It("cannot save when $HOME is empty", func() {
		GinkgoT().Setenv("HOME", "")
		_, _, err := run("config", "set", "host", "x")
		Expect(err).To(MatchError(ContainSubstring("$HOME")))
	})

	It("reports a config it cannot read", func() {
		Expect(os.WriteFile(filepath.Join(os.Getenv("HOME"), ".config"), nil, 0o600)).To(Succeed())
		_, _, err := run("config", "show")
		Expect(err).To(MatchError(ContainSubstring(".config")))
	})

	It("reports a config it cannot write", func() {
		dir := filepath.Join(os.Getenv("HOME"), ".config", "cllm")
		Expect(os.MkdirAll(filepath.Dir(dir), 0o700)).To(Succeed())
		Expect(os.Mkdir(dir, 0o500)).To(Succeed())
		_, _, err := run("config", "set", "host", "x")
		Expect(err).To(MatchError(ContainSubstring("config.yaml")))
	})

	It("says what is missing", func() {
		out, _, err := run("config", "show")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("host: (unset)\nkey: (unset)\n"))
	})
})

var _ = Describe("cllm config", func() {
	It("remembers the server and key for later runs, in a file only you can read", func() {
		router := serving(&fakeRouter{key: "secret", models: []string{"a"}})
		host, key := os.Getenv("LLM_HOST"), router.key
		GinkgoT().Setenv("LLM_HOST", "")
		GinkgoT().Setenv("LLAMA_API_KEY", "")

		_, _, err := run("config", "set", "host", host)
		Expect(err).NotTo(HaveOccurred())
		_, _, err = run("config", "set", "key", key)
		Expect(err).NotTo(HaveOccurred())

		out, _, err := run("models")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("a\n"))

		file := filepath.Join(os.Getenv("HOME"), ".config", "cllm", "config.yaml")
		info, err := os.Stat(file)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
	})
})
