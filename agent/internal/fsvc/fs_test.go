package fsvc

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unpilot/unpilot/packages/protocol/go"
)

func newSvc(t *testing.T) *Service {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestResolveConfinesToRoot(t *testing.T) {
	s := newSvc(t)
	// Leading ".." segments collapse at the root (like a chroot), so these
	// must all resolve inside it.
	for _, p := range []string{"../etc/passwd", "a/../../x", "/../../x", "..\\..\\x"} {
		abs, err := s.Resolve(p)
		if err != nil {
			continue
		}
		if !strings.HasPrefix(abs, s.Root) {
			t.Fatalf("%q escaped to %q", p, abs)
		}
	}
	abs, err := s.Resolve("src/main.py")
	if err != nil || s.Rel(abs) != "src/main.py" {
		t.Fatalf("got %q %v", abs, err)
	}
}

func TestCRUD(t *testing.T) {
	s := newSvc(t)
	if err := s.Write("src/main.py", []byte("print('hi')\n")); err != nil {
		t.Fatal(err)
	}
	b, err := s.Read("src/main.py")
	if err != nil || string(b) != "print('hi')\n" {
		t.Fatalf("read %q %v", b, err)
	}
	if err := s.Rename("src/main.py", "app/main.py"); err != nil {
		t.Fatal(err)
	}
	ents, err := s.List("", true)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, e := range ents {
		paths[e.Path] = true
	}
	if !paths["app/main.py"] || paths["src/main.py"] {
		t.Fatalf("listing: %v", paths)
	}
	if err := s.Delete("app"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Read("app/main.py"); err == nil {
		t.Fatal("expected read after delete to fail")
	}
	if err := s.Delete(""); err == nil {
		t.Fatal("deleting the root must fail")
	}
}

func TestRecursiveListSkipsIgnored(t *testing.T) {
	s := newSvc(t)
	_ = s.Write("node_modules/x/index.js", []byte("x"))
	_ = s.Write("index.js", []byte("y"))
	ents, _ := s.List("", true)
	for _, e := range ents {
		if e.Path == "node_modules/x/index.js" {
			t.Fatal("recursive list descended into node_modules")
		}
	}
}

func TestSearchGo(t *testing.T) {
	s := newSvc(t)
	_ = s.Write("a.py", []byte("def foo():\n    return 42\n"))
	_ = s.Write("b.js", []byte("const Foo = 1\n"))
	hits, err := s.searchGo(context.Background(), "foo", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("hits: %+v", hits)
	}
	hits, _ = s.searchGo(context.Background(), `return \d+`, true, "*.py")
	if len(hits) != 1 || hits[0].Line != 2 || hits[0].Col != 5 {
		t.Fatalf("regex hits: %+v", hits)
	}
}

func TestWatcherReportsChanges(t *testing.T) {
	s := newSvc(t)
	var mu sync.Mutex
	got := map[string]string{}
	w, err := s.Watch(func(c protocol.FSChanged) {
		mu.Lock()
		got[c.Path] = c.Kind
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	_ = s.Write("new/file.txt", []byte("x"))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		_, ok := got["new/file.txt"]
		mu.Unlock()
		if ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("no event for new/file.txt within 2s; got %v", got)
}
