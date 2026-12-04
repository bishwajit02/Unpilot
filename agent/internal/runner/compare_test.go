package runner

import "testing"

func TestCompare(t *testing.T) {
	cases := []struct {
		exp, act string
		same     bool
	}{
		{"1 2\n3", "1 2  \r\n3\n\n", true},
		{"a", "b", false},
		{"a\nb", "a", false},
		{"a", "a\nb", false},
		{"", "\n\n", true},
	}
	for _, c := range cases {
		if _, same := Compare(c.exp, c.act); same != c.same {
			t.Errorf("Compare(%q,%q) = %v", c.exp, c.act, same)
		}
	}
}

func TestDetectLang(t *testing.T) {
	for f, want := range map[string]string{"a.py": "python", "x/y.CPP": "cpp", "s.mjs": "javascript", "t.ts": "typescript", "i.html": ""} {
		if got := DetectLang(f); got != want {
			t.Errorf("%s: got %q want %q", f, got, want)
		}
	}
}

func TestVerdict(t *testing.T) {
	l := Normalize(DefaultLimits)
	if v := verdict(exitOf(0, ""), l, false, false, false); v != "OK" {
		t.Error(v)
	}
	if v := verdict(exitOf(1, ""), l, false, false, false); v != "RE" {
		t.Error(v)
	}
	if v := verdict(exitOf(-1, "SIGKILL"), l, true, false, false); v != "TLE" {
		t.Error(v)
	}
	if v := verdict(exitOf(-1, "SIGKILL"), l, false, true, false); v != "OLE" {
		t.Error(v)
	}
	if v := verdict(exitOf(-1, "SIGKILL"), l, false, false, true); v != "KILLED" {
		t.Error(v)
	}
}
