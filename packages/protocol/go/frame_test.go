package protocol

import (
	"bufio"
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	in := MustNew(ChannelFS, MsgFsWrite, 42, FSRequest{ID: 7, Path: "main.py", Content: []byte("print(1)\n")})
	b, err := in.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	out, err := Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if out.Channel != ChannelFS || out.Type != MsgFsWrite || out.Seq != 42 {
		t.Fatalf("header mismatch: %+v", out)
	}
	var req FSRequest
	if err := out.Decode(&req); err != nil {
		t.Fatal(err)
	}
	if req.ID != 7 || req.Path != "main.py" || string(req.Content) != "print(1)\n" {
		t.Fatalf("payload mismatch: %+v", req)
	}
}

func TestRawBytesPayload(t *testing.T) {
	in := MustNew(16, MsgTermOut, 9, []byte("\x1b[31mhi\x1b[0m"))
	b, _ := in.Marshal()
	out, err := Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	got, err := out.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "\x1b[31mhi\x1b[0m" {
		t.Fatalf("got %q", got)
	}
}

func TestNilPayload(t *testing.T) {
	in := MustNew(ChannelControl, MsgPing, 1, nil)
	b, _ := in.Marshal()
	out, err := Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if out.Type != MsgPing {
		t.Fatalf("type %d", out.Type)
	}
}

func TestPeekHeader(t *testing.T) {
	b, _ := MustNew(300, MsgRunStart, 123456, RunStart{File: "a.cpp"}).Marshal()
	ch, typ, seq, err := PeekHeader(b)
	if err != nil || ch != 300 || typ != MsgRunStart || seq != 123456 {
		t.Fatalf("got %d %d %d %v", ch, typ, seq, err)
	}
}

func TestStreamFraming(t *testing.T) {
	var buf bytes.Buffer
	a, _ := MustNew(0, MsgHello, 1, Hello{Client: "test", Protocol: ProtocolVersion}).Marshal()
	c, _ := MustNew(16, MsgTermIn, 2, []byte("ls\r")).Marshal()
	if err := WriteStream(&buf, a); err != nil {
		t.Fatal(err)
	}
	if err := WriteStream(&buf, c); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(&buf)
	for _, want := range [][]byte{a, c} {
		got, err := ReadStream(r)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("stream mismatch")
		}
	}
}

// Must match the literal in ts/src/frame.test.ts ("decodes Go-encoded frames").
func TestCompactEncodingMatchesTSFixture(t *testing.T) {
	b, err := MustNew(1, MsgFsWrite, 42, map[string]any{"id": 7}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x94, 0x01, 0x0c, 0x2a, 0x81, 0xa2, 0x69, 0x64, 0x07}
	if !bytes.Equal(b, want) {
		t.Fatalf("got % x, want % x", b, want)
	}
}

func TestRejectsBadFrames(t *testing.T) {
	if _, err := Unmarshal([]byte{0x93, 0x00, 0x01, 0x02}); err == nil {
		t.Fatal("expected error for 3-element array")
	}
	if _, err := Unmarshal([]byte{0xff}); err == nil {
		t.Fatal("expected error for garbage")
	}
}
