// Package ports detects TCP ports that user processes listen on, so the
// gateway can offer them as preview URLs (ARCHITECTURE.md §3.5).
package ports

import (
	"bufio"
	"context"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Parse reads /proc/net/tcp-format content and returns listening ports.
func Parse(content string) []int {
	var out []int
	sc := bufio.NewScanner(strings.NewReader(content))
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue // header
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 || fields[3] != "0A" { // 0A = TCP_LISTEN
			continue
		}
		local := fields[1]
		i := strings.LastIndexByte(local, ':')
		if i < 0 {
			continue
		}
		p, err := strconv.ParseInt(local[i+1:], 16, 32)
		if err == nil && p > 0 {
			out = append(out, int(p))
		}
	}
	return out
}

func scan() map[int]bool {
	found := map[int]bool{}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, p := range Parse(string(b)) {
			found[p] = true
		}
	}
	return found
}

// Watch polls every interval and calls onChange with newly opened and closed
// ports. Ports in ignore (the agent's own) are never reported.
func Watch(ctx context.Context, interval time.Duration, ignore map[int]bool, onChange func(opened, closed []int)) {
	prev := map[int]bool{}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		cur := scan()
		for p := range ignore {
			delete(cur, p)
		}
		var opened, closed []int
		for p := range cur {
			if !prev[p] {
				opened = append(opened, p)
			}
		}
		for p := range prev {
			if !cur[p] {
				closed = append(closed, p)
			}
		}
		if len(opened) > 0 || len(closed) > 0 {
			sort.Ints(opened)
			sort.Ints(closed)
			onChange(opened, closed)
		}
		prev = cur
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
