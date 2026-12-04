package fsvc

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/unpilot/unpilot/packages/protocol/go"
)

// Watcher reports changes anywhere in the workspace (except Ignored dirs) so
// the editor learns about edits made from the terminal (git checkout, sed,
// code generators) — the `file_change` provenance source in §6.5.
type Watcher struct {
	svc *Service
	w   *fsnotify.Watcher

	mu      sync.Mutex
	pending map[string]string // path -> kind, debounced
	emit    func(protocol.FSChanged)
	done    chan struct{}
}

const debounce = 40 * time.Millisecond

func (s *Service) Watch(emit func(protocol.FSChanged)) (*Watcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &Watcher{svc: s, w: fw, pending: map[string]string{}, emit: emit, done: make(chan struct{})}
	w.addTree(s.Root, false)
	go w.loop()
	return w, nil
}

func (w *Watcher) Close() error {
	close(w.done)
	return w.w.Close()
}

// addTree watches root and its subdirectories. With report set (a directory
// that just appeared), entries already inside it are reported as created:
// they may have been written before the watch was in place (mkdir -p a/b &&
// echo > a/b/c is faster than the event loop).
func (w *Watcher) addTree(root string, report bool) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != w.svc.Root && Ignored[d.Name()] {
				return filepath.SkipDir
			}
			_ = w.w.Add(p)
		}
		if report && p != root {
			if rel := w.svc.Rel(p); rel != "" {
				w.mu.Lock()
				w.pending[rel] = "create"
				w.mu.Unlock()
			}
		}
		return nil
	})
}

func (w *Watcher) loop() {
	ticker := time.NewTicker(debounce)
	defer ticker.Stop()
	for {
		select {
		case <-w.done:
			return
		case ev, ok := <-w.w.Events:
			if !ok {
				return
			}
			w.handle(ev)
		case <-w.w.Errors:
			// Overflow or similar: nothing sensible to do but keep going.
		case <-ticker.C:
			w.flush()
		}
	}
}

func (w *Watcher) handle(ev fsnotify.Event) {
	rel := w.svc.Rel(ev.Name)
	if rel == "" {
		return
	}
	for dir := filepath.Dir(ev.Name); dir != w.svc.Root && len(dir) > len(w.svc.Root); dir = filepath.Dir(dir) {
		if Ignored[filepath.Base(dir)] {
			return
		}
	}
	if Ignored[filepath.Base(ev.Name)] && !ev.Has(fsnotify.Create) && !ev.Has(fsnotify.Remove) {
		return
	}
	kind := ""
	switch {
	case ev.Has(fsnotify.Create):
		kind = "create"
		if info, err := os.Stat(ev.Name); err == nil && info.IsDir() && !Ignored[info.Name()] {
			w.addTree(ev.Name, true)
		}
	case ev.Has(fsnotify.Remove):
		kind = "remove"
	case ev.Has(fsnotify.Rename):
		kind = "rename"
	case ev.Has(fsnotify.Write):
		kind = "write"
	default:
		return // chmod
	}
	w.mu.Lock()
	// create followed by write in one window is still a create.
	if prev, ok := w.pending[rel]; !ok || prev != "create" || kind == "remove" {
		w.pending[rel] = kind
	}
	w.mu.Unlock()
}

func (w *Watcher) flush() {
	w.mu.Lock()
	if len(w.pending) == 0 {
		w.mu.Unlock()
		return
	}
	batch := w.pending
	w.pending = map[string]string{}
	w.mu.Unlock()
	for p, k := range batch {
		w.emit(protocol.FSChanged{Path: p, Kind: k})
	}
}
