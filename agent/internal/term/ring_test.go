package term

import (
	"bytes"
	"testing"
)

func TestRingSince(t *testing.T) {
	r := NewRing(8)
	r.Write([]byte("abc"))
	r.Write([]byte("defg"))
	if got, tr := r.Since(0); string(got) != "abcdefg" || tr {
		t.Fatalf("got %q %v", got, tr)
	}
	if got, _ := r.Since(4); string(got) != "efg" {
		t.Fatalf("got %q", got)
	}
	r.Write([]byte("hijk")) // total 11, ring holds "defghijk"
	got, tr := r.Since(0)
	if string(got) != "defghijk" || !tr {
		t.Fatalf("got %q %v", got, tr)
	}
	if got, tr := r.Since(9); string(got) != "jk" || tr {
		t.Fatalf("got %q %v", got, tr)
	}
	if got, _ := r.Since(11); got != nil {
		t.Fatalf("expected nil, got %q", got)
	}
}

func TestRingLargeWrite(t *testing.T) {
	r := NewRing(4)
	r.Write([]byte("xy"))
	r.Write([]byte("0123456789"))
	got, _ := r.Since(0)
	if !bytes.Equal(got, []byte("6789")) {
		t.Fatalf("got %q", got)
	}
	r.Write([]byte("AB"))
	got, _ = r.Since(r.Total() - 3)
	if string(got) != "9AB" {
		t.Fatalf("got %q", got)
	}
}
