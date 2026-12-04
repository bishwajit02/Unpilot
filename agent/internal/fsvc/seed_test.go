package fsvc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeed(t *testing.T) {
	tpl := t.TempDir()
	_ = os.MkdirAll(filepath.Join(tpl, "cpp", "tests"), 0o755)
	_ = os.WriteFile(filepath.Join(tpl, "cpp", "main.cpp"), []byte("int main(){}"), 0o644)
	_ = os.WriteFile(filepath.Join(tpl, "cpp", "tests", "1.in"), []byte("1"), 0o644)

	s := newSvc(t)
	seeded, err := s.Seed(tpl, "cpp")
	if err != nil || !seeded {
		t.Fatalf("seed: %v %v", seeded, err)
	}
	if b, _ := s.Read("tests/1.in"); string(b) != "1" {
		t.Fatal("template file missing")
	}
	// Second call is a no-op even after the user deletes everything.
	_ = s.Delete("main.cpp")
	_ = s.Delete("tests")
	if seeded, _ := s.Seed(tpl, "cpp"); seeded {
		t.Fatal("re-seeded an already seeded workspace")
	}
	if _, err := s.Seed(tpl, "../etc"); err == nil {
		t.Fatal("path traversal in template name accepted")
	}
}

func TestSeedSkipsNonEmpty(t *testing.T) {
	tpl := t.TempDir()
	_ = os.MkdirAll(filepath.Join(tpl, "python"), 0o755)
	_ = os.WriteFile(filepath.Join(tpl, "python", "main.py"), []byte("x"), 0o644)
	s := newSvc(t)
	_ = s.Write("mine.py", []byte("y"))
	if seeded, _ := s.Seed(tpl, "python"); seeded {
		t.Fatal("seeded over existing files")
	}
	if _, err := s.Read("main.py"); err == nil {
		t.Fatal("template file was written into a non-empty workspace")
	}
}
