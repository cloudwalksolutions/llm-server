package skills

import (
	"embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed all:files
var files embed.FS

func Install(dir string) ([]string, error) {
	shipped, _ := fs.Sub(files, "files")
	entries, _ := fs.ReadDir(shipped, ".")
	var installed []string
	for _, entry := range entries {
		target := filepath.Join(dir, entry.Name())
		one, _ := fs.Sub(shipped, entry.Name())
		if err := errors.Join(os.RemoveAll(target), os.CopyFS(target, one)); err != nil {
			return installed, err
		}
		installed = append(installed, target)
	}
	return installed, nil
}
