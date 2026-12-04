// Package runner implements the Run button and test-case runner
// (ARCHITECTURE.md §5): per-language commands, a content-addressed binary
// cache for C/C++, resource limits, streamed output and verdicts.
package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Plan describes how to run one file.
type Plan struct {
	Lang    string
	Dir     string   // working directory for the program
	Compile []string // nil for interpreted languages
	BinPath string   // compiled output (content-addressed); empty if interpreted
	Run     []string
	Env     []string
	Native  bool // native code: address-space limit is safe to apply
}

var extLang = map[string]string{
	".py": "python", ".pyw": "python",
	".js": "javascript", ".mjs": "javascript", ".cjs": "javascript",
	".ts": "typescript", ".mts": "typescript", ".cts": "typescript",
	".cpp": "cpp", ".cc": "cpp", ".cxx": "cpp", ".c++": "cpp",
	".c":  "c",
	".sh": "bash", ".bash": "bash",
}

// DetectLang maps a filename to a language id.
func DetectLang(file string) string {
	return extLang[strings.ToLower(filepath.Ext(file))]
}

// Planner resolves run plans. WorkspaceRoot and CacheDir are absolute.
type Planner struct {
	WorkspaceRoot string
	CacheDir      string
	lookPath      func(string) (string, error)
}

func NewPlanner(root, cacheDir string) *Planner {
	return &Planner{WorkspaceRoot: root, CacheDir: cacheDir, lookPath: exec.LookPath}
}

func (p *Planner) has(bin string) bool {
	_, err := p.lookPath(bin)
	return err == nil
}

// Plan builds the commands for absFile. lang may be empty (auto-detect);
// profile is "debug" (default) or "release".
func (p *Planner) Plan(absFile, lang, profile string) (*Plan, error) {
	if lang == "" {
		lang = DetectLang(absFile)
	}
	dir := filepath.Dir(absFile)
	pl := &Plan{Lang: lang, Dir: dir}
	switch lang {
	case "python":
		py := "python3"
		venv := filepath.Join(p.WorkspaceRoot, ".venv", "bin", "python")
		if _, err := os.Stat(venv); err == nil {
			py = venv
		}
		pl.Run = []string{py, "-X", "frozen_modules=on", absFile}
		pl.Env = []string{"PYTHONUNBUFFERED=1", "PYTHONDONTWRITEBYTECODE=1"}
	case "javascript":
		pl.Run = []string{"node", absFile}
	case "typescript":
		if p.has("tsx") {
			pl.Run = []string{"tsx", absFile}
		} else {
			// Node 22.6+ can run TS by stripping types.
			pl.Run = []string{"node", "--experimental-strip-types", "--no-warnings=ExperimentalWarning", absFile}
		}
	case "bash":
		pl.Run = []string{"bash", absFile}
	case "cpp", "c":
		if err := p.planNative(pl, absFile, lang, profile); err != nil {
			return nil, err
		}
	case "":
		return nil, fmt.Errorf("don't know how to run %s; HTML/CSS and Markdown use the preview pane", filepath.Base(absFile))
	default:
		return nil, fmt.Errorf("unsupported language %q", lang)
	}
	return pl, nil
}

func (p *Planner) planNative(pl *Plan, absFile, lang, profile string) error {
	var cc string
	var flags []string
	if lang == "cpp" {
		cc = "g++"
		flags = []string{"-std=c++20"}
	} else {
		cc = "gcc"
		flags = []string{"-std=c17"}
	}
	if profile == "release" {
		flags = append(flags, "-O2")
	} else {
		flags = append(flags, "-O0", "-g")
	}
	flags = append(flags, "-Wall", "-Wextra")
	if p.has("mold") {
		flags = append(flags, "-fuse-ld=mold")
	}
	if lang == "c" {
		flags = append(flags, "-lm")
	}
	key, err := p.cacheKey(absFile, cc, flags)
	if err != nil {
		return err
	}
	pl.BinPath = filepath.Join(p.CacheDir, "bin", key)
	pl.Compile = append(append([]string{cc}, flags...), absFile, "-o", pl.BinPath+".tmp")
	pl.Run = []string{pl.BinPath}
	pl.Native = true
	return nil
}

// cacheKey hashes everything that affects the binary: compiler, flags, the
// source, and local headers next to it (a cheap stand-in for a full
// dependency scan; ccache handles system headers).
func (p *Planner) cacheKey(absFile, cc string, flags []string) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "unpilot-bin-v1\x00%s\x00%s\x00", cc, strings.Join(flags, "\x00"))
	if ver, err := exec.Command(cc, "-dumpfullversion").Output(); err == nil {
		h.Write(ver)
	}
	src, err := os.ReadFile(absFile)
	if err != nil {
		return "", err
	}
	h.Write(src)
	ents, _ := os.ReadDir(filepath.Dir(absFile))
	var headers []string
	for _, e := range ents {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".h", ".hpp", ".hh", ".hxx", ".inl", ".ipp":
			headers = append(headers, e.Name())
		}
	}
	sort.Strings(headers)
	for _, name := range headers {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(absFile), name))
		if err == nil {
			fmt.Fprintf(h, "\x00%s\x00", name)
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:32], nil
}
