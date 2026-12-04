// Package fsvc implements the fs.* channel: file operations confined to the
// workspace root, a recursive watcher, and ripgrep-backed search.
package fsvc

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/unpilot/unpilot/packages/protocol/go"
)

const (
	MaxReadBytes   = 8 << 20
	MaxSearchHits  = 2000
	MaxListEntries = 20000
)

// Ignored directories are skipped by recursive listing, watching and the
// fallback search. They are still reachable via explicit, non-recursive
// fs.list calls.
var Ignored = map[string]bool{
	".git": true, "node_modules": true, ".venv": true, "venv": true,
	"__pycache__": true, "build": true, "dist": true, "vcpkg_installed": true,
	".cache": true, ".mypy_cache": true, ".ruff_cache": true, ".pytest_cache": true,
}

var ErrOutsideRoot = errors.New("path escapes the workspace")

type Service struct {
	Root string // absolute, cleaned
}

func New(root string) (*Service, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	return &Service{Root: filepath.Clean(abs)}, nil
}

// Resolve maps a workspace-relative path ("src/main.py", "/src/main.py" or "")
// to an absolute path under Root.
func (s *Service) Resolve(p string) (string, error) {
	p = strings.ReplaceAll(p, "\\", "/")
	clean := path.Clean("/" + p)
	abs := filepath.Join(s.Root, filepath.FromSlash(clean))
	rel, err := filepath.Rel(s.Root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrOutsideRoot
	}
	return abs, nil
}

// Rel converts an absolute path back to a workspace path ("src/main.py").
func (s *Service) Rel(abs string) string {
	rel, err := filepath.Rel(s.Root, abs)
	if err != nil {
		return ""
	}
	if rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func (s *Service) entry(abs string, info fs.FileInfo) protocol.FSEntry {
	return protocol.FSEntry{
		Name:  info.Name(),
		Path:  s.Rel(abs),
		Dir:   info.IsDir(),
		Size:  info.Size(),
		Mtime: info.ModTime().UnixMilli(),
	}
}

func (s *Service) List(p string, recursive bool) ([]protocol.FSEntry, error) {
	abs, err := s.Resolve(p)
	if err != nil {
		return nil, err
	}
	var out []protocol.FSEntry
	if !recursive {
		ents, err := os.ReadDir(abs)
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			info, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, s.entry(filepath.Join(abs, e.Name()), info))
		}
	} else {
		err = filepath.WalkDir(abs, func(fp string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entries are skipped
			}
			if fp == abs {
				return nil
			}
			if d.IsDir() && Ignored[d.Name()] {
				info, _ := d.Info()
				if info != nil {
					out = append(out, s.entry(fp, info))
				}
				return filepath.SkipDir
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			out = append(out, s.entry(fp, info))
			if len(out) >= MaxListEntries {
				return filepath.SkipAll
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir && path.Dir(out[i].Path) == path.Dir(out[j].Path) {
			return out[i].Dir
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func (s *Service) Read(p string) ([]byte, error) {
	abs, err := s.Resolve(p)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", p)
	}
	if info.Size() > MaxReadBytes {
		return nil, fmt.Errorf("%s is too large to open in the editor (%d MB limit)", p, MaxReadBytes>>20)
	}
	return os.ReadFile(abs)
}

// Write writes content in place (keeping the inode, so tools watching the
// file see a normal modification) and creates parent directories.
func (s *Service) Write(p string, content []byte) error {
	abs, err := s.Resolve(p)
	if err != nil {
		return err
	}
	if abs == s.Root {
		return errors.New("cannot write the workspace root")
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	return os.WriteFile(abs, content, 0o644)
}

func (s *Service) Mkdir(p string) error {
	abs, err := s.Resolve(p)
	if err != nil {
		return err
	}
	return os.MkdirAll(abs, 0o755)
}

func (s *Service) Rename(from, to string) error {
	a, err := s.Resolve(from)
	if err != nil {
		return err
	}
	b, err := s.Resolve(to)
	if err != nil {
		return err
	}
	if a == s.Root || b == s.Root {
		return errors.New("cannot rename the workspace root")
	}
	if _, err := os.Stat(b); err == nil {
		return fmt.Errorf("%s already exists", to)
	}
	if err := os.MkdirAll(filepath.Dir(b), 0o755); err != nil {
		return err
	}
	return os.Rename(a, b)
}

func (s *Service) Delete(p string) error {
	abs, err := s.Resolve(p)
	if err != nil {
		return err
	}
	if abs == s.Root {
		return errors.New("cannot delete the workspace root")
	}
	if _, err := os.Lstat(abs); err != nil {
		return err
	}
	return os.RemoveAll(abs)
}

// Search finds query in workspace files using ripgrep when available,
// falling back to a Go implementation.
func (s *Service) Search(ctx context.Context, query string, isRegex bool, glob string) ([]protocol.SearchMatch, error) {
	if query == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if rg, err := exec.LookPath("rg"); err == nil {
		return s.searchRG(ctx, rg, query, isRegex, glob)
	}
	return s.searchGo(ctx, query, isRegex, glob)
}

func (s *Service) searchRG(ctx context.Context, rg, query string, isRegex bool, glob string) ([]protocol.SearchMatch, error) {
	args := []string{"--vimgrep", "--no-heading", "--color=never", "--max-columns=400", "--max-count=200", "--smart-case"}
	if !isRegex {
		args = append(args, "--fixed-strings")
	}
	if glob != "" {
		args = append(args, "--glob", glob)
	}
	args = append(args, "--", query, ".")
	cmd := exec.CommandContext(ctx, rg, args...)
	cmd.Dir = s.Root
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) { // 1 = no matches
		return nil, fmt.Errorf("search failed: %w", err)
	}
	var out []protocol.SearchMatch
	sc := bufio.NewScanner(&stdout)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() && len(out) < MaxSearchHits {
		// path:line:col:text
		parts := strings.SplitN(sc.Text(), ":", 4)
		if len(parts) != 4 {
			continue
		}
		line, _ := strconv.Atoi(parts[1])
		col, _ := strconv.Atoi(parts[2])
		out = append(out, protocol.SearchMatch{
			Path: strings.TrimPrefix(filepath.ToSlash(parts[0]), "./"),
			Line: line, Col: col, Text: parts[3],
		})
	}
	return out, nil
}

func (s *Service) searchGo(ctx context.Context, query string, isRegex bool, glob string) ([]protocol.SearchMatch, error) {
	var re *regexp.Regexp
	var err error
	if isRegex {
		re, err = regexp.Compile(query)
	} else {
		re, err = regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	}
	if err != nil {
		return nil, err
	}
	var out []protocol.SearchMatch
	err = filepath.WalkDir(s.Root, func(fp string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		if d.IsDir() {
			if Ignored[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if glob != "" {
			if ok, _ := path.Match(glob, d.Name()); !ok {
				return nil
			}
		}
		f, err := os.Open(fp)
		if err != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		ln := 0
		for sc.Scan() {
			ln++
			text := sc.Text()
			if strings.IndexByte(text, 0) >= 0 {
				return nil // binary
			}
			if loc := re.FindStringIndex(text); loc != nil {
				out = append(out, protocol.SearchMatch{Path: s.Rel(fp), Line: ln, Col: loc[0] + 1, Text: text})
				if len(out) >= MaxSearchHits {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	return out, err
}
