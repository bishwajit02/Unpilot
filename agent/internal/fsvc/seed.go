package fsvc

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

const seedMarker = ".unpilot/.seeded"

var templateName = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// Seed copies templatesDir/<name> into the workspace if the workspace has
// never been seeded and is empty. It is idempotent: a marker file records
// that seeding happened, so deleting every file later doesn't re-seed.
func (s *Service) Seed(templatesDir, name string) (bool, error) {
	if name == "" {
		return false, nil
	}
	if !templateName.MatchString(name) {
		return false, errors.New("invalid template name")
	}
	marker := filepath.Join(s.Root, filepath.FromSlash(seedMarker))
	if _, err := os.Stat(marker); err == nil {
		return false, nil
	}
	ents, err := os.ReadDir(s.Root)
	if err != nil {
		return false, err
	}
	for _, e := range ents {
		if e.Name() != "lost+found" && e.Name() != ".unpilot" {
			// Not empty (e.g. imported from git): just mark it.
			return false, writeMarker(marker, name)
		}
	}
	src := filepath.Join(templatesDir, name)
	if _, err := os.Stat(src); err != nil {
		return false, err
	}
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		dst := filepath.Join(s.Root, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFile(p, dst)
	})
	if err != nil {
		return false, err
	}
	return true, writeMarker(marker, name)
}

func writeMarker(marker, name string) error {
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(name+"\n"), 0o644)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
