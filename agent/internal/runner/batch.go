package runner

import (
	"bytes"
	"fmt"
	"strings"
	"sync"

	"github.com/unpilot/unpilot/packages/protocol/go"
)

const maxCaseOutput = 1 << 20

// captureOutput collects stdout/stderr for one test case.
type captureOutput struct {
	mu             sync.Mutex
	stdout, stderr bytes.Buffer
}

func (c *captureOutput) Phase(protocol.RunPhase) {}
func (c *captureOutput) Stdout(b []byte) {
	c.mu.Lock()
	if c.stdout.Len() < maxCaseOutput {
		c.stdout.Write(b)
	}
	c.mu.Unlock()
}
func (c *captureOutput) Stderr(b []byte) {
	c.mu.Lock()
	if c.stderr.Len() < 64<<10 {
		c.stderr.Write(b)
	}
	c.mu.Unlock()
}

// RunCase executes one test case against an already-built plan.
func RunCase(pl *Plan, limits protocol.Limits, tc protocol.TestCase) protocol.CaseResult {
	limits = Normalize(limits)
	if limits.OutputBytes > maxCaseOutput {
		limits.OutputBytes = maxCaseOutput
	}
	capt := &captureOutput{}
	p, err := Start(pl, limits, nil, []byte(tc.Stdin), false, capt)
	if err != nil {
		return protocol.CaseResult{Verdict: protocol.VerdictRE, Stderr: err.Error()}
	}
	ex := p.Wait(limits)
	res := protocol.CaseResult{
		WallMs: ex.WallMs, CPUMs: ex.CPUMs, MaxRSSKB: ex.MaxRSSKB,
		Stdout: capt.stdout.String(), Stderr: capt.stderr.String(),
	}
	switch ex.Verdict {
	case protocol.VerdictOK:
		if diff, same := Compare(tc.Expected, res.Stdout); same {
			res.Verdict = protocol.VerdictAC
		} else {
			res.Verdict = protocol.VerdictWA
			res.Diff = diff
		}
	default:
		res.Verdict = ex.Verdict
	}
	return res
}

// Compare checks output against expected, ignoring trailing whitespace on
// each line and trailing blank lines (§5.4). On mismatch it describes the
// first differing line.
func Compare(expected, actual string) (diff string, same bool) {
	e := normLines(expected)
	a := normLines(actual)
	n := max(len(e), len(a))
	for i := 0; i < n; i++ {
		var el, al string
		if i < len(e) {
			el = e[i]
		}
		if i < len(a) {
			al = a[i]
		}
		if el != al {
			switch {
			case i >= len(a):
				return fmt.Sprintf("line %d: expected %q, output ended", i+1, el), false
			case i >= len(e):
				return fmt.Sprintf("line %d: unexpected extra output %q", i+1, al), false
			default:
				return fmt.Sprintf("line %d:\n- expected: %q\n+ actual:   %q", i+1, el, al), false
			}
		}
	}
	return "", true
}

func normLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
