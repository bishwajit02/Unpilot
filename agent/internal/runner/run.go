package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/unpilot/unpilot/packages/protocol/go"
)

// Defaults from ARCHITECTURE.md §4.4.
var DefaultLimits = protocol.Limits{
	WallMs:      10_000,
	CPUMs:       10_000,
	MemMB:       512,
	OutputBytes: 4 << 20,
}

const (
	MaxWallMs      = 120_000
	CompileTimeout = 60 * time.Second
)

// Normalize fills zero fields from DefaultLimits and clamps to maxima.
func Normalize(l protocol.Limits) protocol.Limits {
	if l.WallMs <= 0 {
		l.WallMs = DefaultLimits.WallMs
	}
	l.WallMs = min(l.WallMs, MaxWallMs)
	if l.CPUMs <= 0 {
		l.CPUMs = DefaultLimits.CPUMs
	}
	l.CPUMs = min(l.CPUMs, MaxWallMs)
	if l.MemMB <= 0 {
		l.MemMB = DefaultLimits.MemMB
	}
	l.MemMB = min(l.MemMB, 2048)
	if l.OutputBytes <= 0 {
		l.OutputBytes = DefaultLimits.OutputBytes
	}
	l.OutputBytes = min(l.OutputBytes, 16<<20)
	return l
}

// Output receives a run's events. Implementations must be safe for
// concurrent use (stdout and stderr are pumped from separate goroutines).
type Output interface {
	Phase(protocol.RunPhase)
	Stdout([]byte)
	Stderr([]byte)
}

// EnsureBuilt compiles pl if needed. It returns compile time, whether the
// binary came from cache, and a non-nil error on compile failure (compiler
// output has already been sent to out.Stderr).
func EnsureBuilt(ctx context.Context, pl *Plan, out Output) (compileMs int64, cached bool, err error) {
	if pl.Compile == nil {
		return 0, false, nil
	}
	if _, err := os.Stat(pl.BinPath); err == nil {
		return 0, true, nil
	}
	if err := os.MkdirAll(dirOf(pl.BinPath), 0o755); err != nil {
		return 0, false, err
	}
	// Show the command without the internal cache output path.
	out.Phase(protocol.RunPhase{Phase: "compile", Command: displayCmd(pl.Compile[:len(pl.Compile)-2])})
	ctx, cancel := context.WithTimeout(ctx, CompileTimeout)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, pl.Compile[0], pl.Compile[1:]...)
	cmd.Dir = pl.Dir
	cmd.Env = append(os.Environ(), "GCC_COLORS=error=01;31:warning=01;35:note=01;36:locus=01", "CCACHE_DIR=/var/cache/unpilot/ccache")
	var stderr bytes.Buffer
	cmd.Stdout = &stderr
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	compileMs = time.Since(start).Milliseconds()
	if stderr.Len() > 0 {
		out.Stderr(stderr.Bytes())
	}
	if runErr != nil {
		_ = os.Remove(pl.BinPath + ".tmp")
		if ctx.Err() != nil {
			return compileMs, false, fmt.Errorf("compilation timed out after %s", CompileTimeout)
		}
		return compileMs, false, errors.New("compilation failed")
	}
	if err := os.Rename(pl.BinPath+".tmp", pl.BinPath); err != nil {
		return compileMs, false, err
	}
	return compileMs, false, nil
}

// Proc is a running program.
type Proc struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	mu       sync.Mutex
	killed   bool
	timedOut bool
	overflow bool
	done     chan struct{}
	start    time.Time
}

// Start launches pl.Run under limits. Unless interactive, stdin is written
// and closed; interactive runs keep stdin open for WriteStdin.
func Start(pl *Plan, limits protocol.Limits, args []string, stdin []byte, interactive bool, out Output) (*Proc, error) {
	limits = Normalize(limits)
	argv := wrapLimits(append(append([]string{}, pl.Run...), args...), limits, pl.Native)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = pl.Dir
	cmd.Env = append(os.Environ(), pl.Env...)
	setProcGroup(cmd)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	p := &Proc{cmd: cmd, stdin: stdinPipe, done: make(chan struct{})}
	out.Phase(protocol.RunPhase{Phase: "run", Command: displayCmd(append(append([]string{}, pl.Run...), args...))})
	p.start = time.Now()
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	budget := &outputBudget{left: int64(limits.OutputBytes), onExceed: func() {
		p.mu.Lock()
		p.overflow = true
		p.mu.Unlock()
		p.kill()
	}}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); pump(stdoutPipe, budget, out.Stdout) }()
	go func() { defer wg.Done(); pump(stderrPipe, budget, out.Stderr) }()

	if !interactive {
		go func() {
			_, _ = stdinPipe.Write(stdin)
			_ = stdinPipe.Close()
		}()
	}

	timer := time.AfterFunc(time.Duration(limits.WallMs)*time.Millisecond, func() {
		p.mu.Lock()
		p.timedOut = true
		p.mu.Unlock()
		p.kill()
	})
	go func() {
		wg.Wait() // pipes must be drained before Wait
		timer.Stop()
		close(p.done)
	}()
	return p, nil
}

// WriteStdin feeds interactive input; an empty slice closes stdin (EOF).
func (p *Proc) WriteStdin(b []byte) error {
	if len(b) == 0 {
		return p.stdin.Close()
	}
	_, err := p.stdin.Write(b)
	return err
}

// Kill stops the program at the user's request.
func (p *Proc) Kill() {
	p.mu.Lock()
	p.killed = true
	p.mu.Unlock()
	p.kill()
}

func (p *Proc) kill() {
	if p.cmd.Process != nil {
		killProcGroup(p.cmd.Process.Pid)
	}
}

// Wait blocks until the program exits and returns its stats and verdict.
func (p *Proc) Wait(limits protocol.Limits) protocol.RunExit {
	limits = Normalize(limits)
	<-p.done
	err := p.cmd.Wait()
	wall := time.Since(p.start).Milliseconds()
	ex := protocol.RunExit{WallMs: wall}
	if ps := p.cmd.ProcessState; ps != nil {
		ex.Code = ps.ExitCode()
		ex.CPUMs, ex.MaxRSSKB = usage(ps)
		ex.Signal = signalName(ps)
	} else if err != nil {
		ex.Code = -1
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ex.Verdict = verdict(ex, limits, p.timedOut, p.overflow, p.killed)
	return ex
}

func verdict(ex protocol.RunExit, l protocol.Limits, timedOut, overflow, killed bool) string {
	switch {
	case killed:
		return protocol.VerdictKILLED
	case overflow:
		return protocol.VerdictOLE
	case timedOut || ex.Signal == "SIGXCPU" || ex.CPUMs > int64(l.CPUMs),
		// Hard CPU limit reached (SIGKILL); rusage can read slightly under.
		ex.Signal == "SIGKILL" && ex.CPUMs >= int64(l.CPUMs)*95/100:
		return protocol.VerdictTLE
	case ex.MaxRSSKB > int64(l.MemMB)*1024:
		return protocol.VerdictMLE
	case ex.Code != 0 || ex.Signal != "":
		// Allocation failure under the address-space limit usually surfaces
		// as SIGABRT/SIGSEGV (bad_alloc, NULL deref) near the limit.
		if (ex.Signal == "SIGABRT" || ex.Signal == "SIGSEGV" || ex.Signal == "SIGKILL") && ex.MaxRSSKB > int64(l.MemMB)*1024*85/100 {
			return protocol.VerdictMLE
		}
		return protocol.VerdictRE
	default:
		return protocol.VerdictOK
	}
}

// wrapLimits applies CPU-time (and, for native code, address-space) limits
// via the shell's ulimit, then execs the program so stats are its own.
// Memory for interpreted runtimes is enforced by the sandbox cgroup and
// reported post hoc via max RSS (V8 reserves large virtual ranges, so an
// address-space limit would break Node).
// TODO(phase-7): nested per-run cgroup v2 (memory.max, pids.max) when the
// sandbox exposes a delegated cgroup.
func wrapLimits(argv []string, l protocol.Limits, native bool) []string {
	if _, err := os.Stat("/bin/sh"); err != nil {
		return argv
	}
	cpuSec := (l.CPUMs + 999) / 1000
	// Soft limit → SIGXCPU (reported as TLE); hard limit a second later in
	// case the program ignores SIGXCPU. dash sets both when -H/-S are omitted.
	script := fmt.Sprintf("ulimit -H -t %d; ulimit -S -t %d", cpuSec+1, cpuSec)
	if native {
		// Headroom over the RSS limit: the address space includes code,
		// stacks and allocator slack.
		script += fmt.Sprintf("; ulimit -v %d", (l.MemMB+64)*1024*2)
	}
	script += `; exec "$@"`
	return append([]string{"/bin/sh", "-c", script, "unpilot-run"}, argv...)
}

type outputBudget struct {
	mu       sync.Mutex
	left     int64
	exceeded bool
	onExceed func()
}

// take returns how many of n bytes may still be forwarded.
func (b *outputBudget) take(n int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.left <= 0 {
		if !b.exceeded {
			b.exceeded = true
			go b.onExceed()
		}
		return 0
	}
	if int64(n) > b.left {
		n = int(b.left)
	}
	b.left -= int64(n)
	return n
}

// pump forwards a pipe to emit in chunks; data arriving within a few ms is
// merged so a tight print loop doesn't produce one frame per line.
func pump(r io.Reader, budget *outputBudget, emit func([]byte)) {
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if allowed := budget.take(n); allowed > 0 {
				c := make([]byte, allowed)
				copy(c, buf[:allowed])
				emit(c)
			}
		}
		if err != nil {
			return
		}
	}
}

func displayCmd(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if strings.ContainsAny(a, " \t\"'") {
			a = fmt.Sprintf("%q", a)
		}
		parts[i] = a
	}
	return strings.Join(parts, " ")
}

func dirOf(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i < 0 {
		return "."
	}
	return p[:i]
}
