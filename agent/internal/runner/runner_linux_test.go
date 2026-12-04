//go:build linux

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/unpilot/unpilot/packages/protocol/go"
)

type recOut struct {
	mu             sync.Mutex
	stdout, stderr strings.Builder
	phases         []string
}

func (r *recOut) Phase(p protocol.RunPhase) { r.mu.Lock(); r.phases = append(r.phases, p.Phase); r.mu.Unlock() }
func (r *recOut) Stdout(b []byte)           { r.mu.Lock(); r.stdout.Write(b); r.mu.Unlock() }
func (r *recOut) Stderr(b []byte)           { r.mu.Lock(); r.stderr.Write(b); r.mu.Unlock() }

func setup(t *testing.T, name, src string) (*Planner, string) {
	t.Helper()
	root := t.TempDir()
	f := filepath.Join(root, name)
	if err := os.WriteFile(f, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return NewPlanner(root, filepath.Join(root, ".cache-test")), f
}

func runFile(t *testing.T, p *Planner, f string, stdin string, limits protocol.Limits) (protocol.RunExit, *recOut) {
	t.Helper()
	pl, err := p.Plan(f, "", "")
	if err != nil {
		t.Fatal(err)
	}
	out := &recOut{}
	ms, cached, err := EnsureBuilt(context.Background(), pl, out)
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out.stderr.String())
	}
	proc, err := Start(pl, limits, nil, []byte(stdin), false, out)
	if err != nil {
		t.Fatal(err)
	}
	ex := proc.Wait(limits)
	ex.CompileMs, ex.Cached = ms, cached
	return ex, out
}

func TestCppCompileRunAndCache(t *testing.T) {
	p, f := setup(t, "main.cpp", `#include <iostream>
int main(){ int a,b; std::cin>>a>>b; std::cout<<a+b<<"\n"; }`)
	ex, out := runFile(t, p, f, "2 40\n", protocol.Limits{})
	if ex.Verdict != protocol.VerdictOK || strings.TrimSpace(out.stdout.String()) != "42" {
		t.Fatalf("exit %+v stdout %q stderr %q", ex, out.stdout.String(), out.stderr.String())
	}
	if ex.Cached {
		t.Fatal("first run must not be cached")
	}
	ex2, out2 := runFile(t, p, f, "1 1\n", protocol.Limits{})
	if !ex2.Cached || strings.TrimSpace(out2.stdout.String()) != "2" {
		t.Fatalf("second run should hit the binary cache: %+v", ex2)
	}
	for _, ph := range out2.phases {
		if ph == "compile" {
			t.Fatal("cached run should skip the compile phase")
		}
	}
}

func TestCompileError(t *testing.T) {
	p, f := setup(t, "bad.cpp", "int main(){ return x; }")
	pl, _ := p.Plan(f, "", "")
	out := &recOut{}
	if _, _, err := EnsureBuilt(context.Background(), pl, out); err == nil {
		t.Fatal("expected compile error")
	}
	if !strings.Contains(out.stderr.String(), "x") {
		t.Fatalf("compiler output missing: %q", out.stderr.String())
	}
}

func TestRuntimeError(t *testing.T) {
	p, f := setup(t, "crash.c", "#include <stdlib.h>\nint main(){ abort(); }")
	ex, _ := runFile(t, p, f, "", protocol.Limits{})
	if ex.Verdict != protocol.VerdictRE || ex.Signal != "SIGABRT" {
		t.Fatalf("got %+v", ex)
	}
}

func TestWallTimeLimit(t *testing.T) {
	p, f := setup(t, "sleep.sh", "sleep 5")
	ex, _ := runFile(t, p, f, "", protocol.Limits{WallMs: 300})
	if ex.Verdict != protocol.VerdictTLE || ex.WallMs > 2000 {
		t.Fatalf("got %+v", ex)
	}
}

func TestCPUTimeLimit(t *testing.T) {
	p, f := setup(t, "spin.c", "int main(){ volatile unsigned long i=0; for(;;) i++; }")
	ex, _ := runFile(t, p, f, "", protocol.Limits{CPUMs: 1000, WallMs: 5000})
	if ex.Verdict != protocol.VerdictTLE {
		t.Fatalf("got %+v", ex)
	}
}

func TestOutputLimit(t *testing.T) {
	p, f := setup(t, "yes.sh", "yes")
	ex, out := runFile(t, p, f, "", protocol.Limits{OutputBytes: 10000})
	if ex.Verdict != protocol.VerdictOLE {
		t.Fatalf("got %+v", ex)
	}
	if n := out.stdout.Len(); n > 10000 {
		t.Fatalf("forwarded %d bytes past the limit", n)
	}
}

func TestMemoryLimitNative(t *testing.T) {
	p, f := setup(t, "mem.cpp", `#include <vector>
#include <cstdio>
int main(){ std::vector<char> v; for(;;){ v.resize(v.size()+ (64<<20)); for(size_t i=0;i<v.size();i+=4096) v[i]=1; } }`)
	ex, _ := runFile(t, p, f, "", protocol.Limits{MemMB: 128, WallMs: 10000})
	if ex.Verdict != protocol.VerdictMLE {
		t.Fatalf("got %+v", ex)
	}
}

func TestBatch(t *testing.T) {
	p, f := setup(t, "echo.c", "#include <stdio.h>\nint main(){int n; scanf(\"%d\",&n); printf(\"%d  \\n\", n*2);}")
	pl, _ := p.Plan(f, "", "")
	if _, _, err := EnsureBuilt(context.Background(), pl, &recOut{}); err != nil {
		t.Fatal(err)
	}
	ac := RunCase(pl, protocol.Limits{}, protocol.TestCase{Stdin: "21", Expected: "42\n\n"})
	wa := RunCase(pl, protocol.Limits{}, protocol.TestCase{Stdin: "1", Expected: "3"})
	if ac.Verdict != protocol.VerdictAC {
		t.Fatalf("ac: %+v", ac)
	}
	if wa.Verdict != protocol.VerdictWA || !strings.Contains(wa.Diff, "line 1") {
		t.Fatalf("wa: %+v", wa)
	}
}
