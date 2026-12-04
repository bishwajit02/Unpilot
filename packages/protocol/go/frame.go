// Package protocol implements the Unpilot session wire protocol
// (ARCHITECTURE.md §9): msgpack frames [channel:u16, type:u8, seq:u32, payload].
//
// Over the browser WebSocket each binary message is exactly one frame.
// Between gateway and agent (a byte stream) each frame is prefixed with a
// big-endian uint32 length; see ReadStream / WriteStream.
package protocol

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/vmihailenco/msgpack/v5"
)

// MaxFrameSize bounds a single frame (and therefore a single fs.write).
const MaxFrameSize = 16 << 20

// Frame is one protocol message. Payload holds the raw msgpack encoding of
// the payload value; use Decode to unmarshal it, or Bytes for raw-byte
// messages such as term.in / term.out.
type Frame struct {
	Channel uint16
	Type    uint8
	Seq     uint32
	Payload msgpack.RawMessage
}

// ErrFrameTooLarge is returned when a frame exceeds MaxFrameSize.
var ErrFrameTooLarge = errors.New("protocol: frame too large")

// New builds a frame whose payload is v encoded as msgpack.
// A []byte payload is encoded as msgpack bin.
func New(channel uint16, typ uint8, seq uint32, v any) (Frame, error) {
	f := Frame{Channel: channel, Type: typ, Seq: seq}
	if v == nil {
		f.Payload = msgpack.RawMessage{0xc0} // nil
		return f, nil
	}
	b, err := marshalCompact(v)
	if err != nil {
		return f, fmt.Errorf("protocol: encode %s payload: %w", MsgName[typ], err)
	}
	f.Payload = b
	return f, nil
}

// marshalCompact encodes v with the smallest integer encodings, matching
// what @msgpack/msgpack produces in the browser.
func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := msgpack.NewEncoder(&buf)
	enc.UseCompactInts(true)
	enc.UseCompactFloats(true)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MustNew is New for payloads that cannot fail to encode.
func MustNew(channel uint16, typ uint8, seq uint32, v any) Frame {
	f, err := New(channel, typ, seq, v)
	if err != nil {
		panic(err)
	}
	return f
}

// Decode unmarshals the payload into v.
func (f Frame) Decode(v any) error {
	if len(f.Payload) == 0 {
		return nil
	}
	if err := msgpack.Unmarshal(f.Payload, v); err != nil {
		return fmt.Errorf("protocol: decode %s payload: %w", MsgName[f.Type], err)
	}
	return nil
}

// Bytes returns the payload as raw bytes (msgpack bin or str); nil payloads
// return nil.
func (f Frame) Bytes() ([]byte, error) {
	var b []byte
	if err := f.Decode(&b); err != nil {
		return nil, err
	}
	return b, nil
}

// Name returns the spec name of the frame's type.
func (f Frame) Name() string {
	if n, ok := MsgName[f.Type]; ok {
		return n
	}
	return fmt.Sprintf("unknown(%d)", f.Type)
}

// Marshal encodes the frame as a 4-element msgpack array.
func (f Frame) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	buf.Grow(12 + len(f.Payload))
	enc := msgpack.NewEncoder(&buf)
	enc.UseCompactInts(true)
	if err := enc.EncodeArrayLen(4); err != nil {
		return nil, err
	}
	if err := enc.EncodeUint(uint64(f.Channel)); err != nil {
		return nil, err
	}
	if err := enc.EncodeUint(uint64(f.Type)); err != nil {
		return nil, err
	}
	if err := enc.EncodeUint(uint64(f.Seq)); err != nil {
		return nil, err
	}
	payload := f.Payload
	if len(payload) == 0 {
		payload = msgpack.RawMessage{0xc0}
	}
	buf.Write(payload)
	if buf.Len() > MaxFrameSize {
		return nil, ErrFrameTooLarge
	}
	return buf.Bytes(), nil
}

// Unmarshal decodes a frame produced by Marshal (or by the TS client).
func Unmarshal(b []byte) (Frame, error) {
	var f Frame
	if len(b) > MaxFrameSize {
		return f, ErrFrameTooLarge
	}
	dec := msgpack.NewDecoder(bytes.NewReader(b))
	n, err := dec.DecodeArrayLen()
	if err != nil {
		return f, fmt.Errorf("protocol: frame header: %w", err)
	}
	if n != 4 {
		return f, fmt.Errorf("protocol: frame has %d elements, want 4", n)
	}
	if f.Channel, err = dec.DecodeUint16(); err != nil {
		return f, fmt.Errorf("protocol: channel: %w", err)
	}
	if f.Type, err = dec.DecodeUint8(); err != nil {
		return f, fmt.Errorf("protocol: type: %w", err)
	}
	if f.Seq, err = dec.DecodeUint32(); err != nil {
		return f, fmt.Errorf("protocol: seq: %w", err)
	}
	raw, err := dec.DecodeRaw()
	if err != nil {
		return f, fmt.Errorf("protocol: payload: %w", err)
	}
	f.Payload = raw
	return f, nil
}

// PeekHeader decodes only channel, type and seq. The gateway uses it to
// inspect control frames without decoding terminal payloads.
func PeekHeader(b []byte) (channel uint16, typ uint8, seq uint32, err error) {
	dec := msgpack.NewDecoder(bytes.NewReader(b))
	n, err := dec.DecodeArrayLen()
	if err != nil || n != 4 {
		return 0, 0, 0, fmt.Errorf("protocol: bad frame header")
	}
	if channel, err = dec.DecodeUint16(); err != nil {
		return
	}
	if typ, err = dec.DecodeUint8(); err != nil {
		return
	}
	seq, err = dec.DecodeUint32()
	return
}

// WriteStream writes one length-prefixed frame to w.
func WriteStream(w io.Writer, frame []byte) error {
	if len(frame) > MaxFrameSize {
		return ErrFrameTooLarge
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(frame)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(frame)
	return err
}

// ReadStream reads one length-prefixed frame from r.
func ReadStream(r *bufio.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > MaxFrameSize {
		return nil, ErrFrameTooLarge
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}
