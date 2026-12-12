package interp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/TechDufus/go-rust/syntax"
)

// std::io, std::env and std::time natives.

// ---------------------------------------------------------------------------
// Byte helpers

// ioBytes extracts the bytes of a byte slice/array/Vec<u8> or str argument.
func (in *Interp) ioBytes(v Value, pos syntax.Pos) []byte {
	v = peelPointers(v)
	switch v.T {
	case VStr, VString:
		return []byte(v.Str())
	case VArray, VVec, VSlice:
		e := v.List().E
		b := make([]byte, len(e))
		for i, x := range e {
			b[i] = byte(x.N)
		}
		return b
	}
	fail(pos, "expected a byte slice, found `%s`", in.typeName(v))
	return nil
}

func byteVals(b []byte) []Value {
	out := make([]Value, len(b))
	for i, c := range b {
		out[i] = uintV(U8, uint64(c))
	}
	return out
}

// strPlace follows references to the String at the end of a `&mut String`.
func strPlace(v Value) *StrBuf {
	for v.T == VRef {
		v = *v.Ref()
	}
	if v.T == VBox {
		return strPlace(v.R.(*Box).V)
	}
	return v.StrBuf()
}

func vecPlace(v Value) *List {
	for v.T == VRef || v.T == VBox {
		v = deref(v)
	}
	return v.List()
}

// ---------------------------------------------------------------------------
// io::Error

// IoError is io::Error.
type IoError struct {
	kind Value // ErrorKind value
	msg  Value // payload of custom errors (a string or error value)
	cust bool
}

func (*IoError) TypeName() string { return "Error" }

func kindName(v Value) string {
	v = unwrapRefs(v)
	en := v.Enum()
	return en.Def.Variants[en.V].Name
}

var kindDescriptions = map[string]string{
	"NotFound":          "entity not found",
	"PermissionDenied":  "permission denied",
	"ConnectionRefused": "connection refused",
	"ConnectionReset":   "connection reset",
	"BrokenPipe":        "broken pipe",
	"AlreadyExists":     "entity already exists",
	"WouldBlock":        "operation would block",
	"InvalidInput":      "invalid input parameter",
	"InvalidData":       "invalid data",
	"TimedOut":          "timed out",
	"WriteZero":         "write zero",
	"Interrupted":       "operation interrupted",
	"Unsupported":       "unsupported",
	"UnexpectedEof":     "unexpected end of file",
	"OutOfMemory":       "out of memory",
	"Other":             "other error",
}

func (e *IoError) display(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if e.cust {
		in.display(sb, e.msg, st, pos)
		return
	}
	pad(sb, kindDescriptions[kindName(e.kind)], st, '<')
}

func (e *IoError) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	if !e.cust {
		sb.WriteString("Kind(" + kindName(e.kind) + ")")
		return
	}
	debugStructLike(in, sb, st, pos, "Custom", []string{"kind", "error"}, []Value{e.kind, e.msg})
}

func (e *IoError) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*IoError)
	if !ok {
		return false, false
	}
	return kindName(e.kind) == kindName(o.kind), true
}

func (in *Interp) ioErr(kind, msg string) Value {
	k := in.mkVariant("io", "ErrorKind", kind)
	return nativeV(&IoError{kind: k, msg: strV(msg), cust: true})
}

// ---------------------------------------------------------------------------
// Standard streams

// StdioObj is Stdin/StdinLock/Stdout/StdoutLock/Stderr/StderrLock.
type StdioObj struct{ name string }

func (s *StdioObj) TypeName() string { return s.name }

func (s *StdioObj) isErr() bool { return strings.HasPrefix(s.name, "Stderr") }

func (s *StdioObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(s.name + " { .. }")
}

// BufReaderObj is BufReader<R> over stdin or an in-memory source.
type BufReaderObj struct {
	r     *bufio.Reader
	inner Value
}

func (*BufReaderObj) TypeName() string { return "BufReader" }

// BufWriterObj is BufWriter<W> with Rust's 8 KiB buffering behaviour.
type BufWriterObj struct {
	inner Value
	buf   []byte
	cap   int
	dead  bool
}

func (*BufWriterObj) TypeName() string { return "BufWriter" }

func (w *BufWriterObj) needsDrop(in *Interp, depth int) bool { return !w.dead }

func (w *BufWriterObj) drop(in *Interp) {
	if w.dead {
		return
	}
	w.dead = true
	w.flushBuf(in)
}

func (w *BufWriterObj) flushBuf(in *Interp) {
	if len(w.buf) > 0 {
		b := w.buf
		w.buf = nil
		in.ioWriteAll(w.inner, b, syntax.Pos{})
	}
}

func (w *BufWriterObj) write(in *Interp, data []byte, pos syntax.Pos) {
	if len(w.buf)+len(data) > w.cap {
		w.flushBuf(in)
	}
	if len(data) >= w.cap {
		in.ioWriteAll(w.inner, data, pos)
		return
	}
	w.buf = append(w.buf, data...)
}

func (w *BufWriterObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("BufWriter { .. }")
}

// ioWriteAll writes data to any io::Write destination.
func (in *Interp) ioWriteAll(dst Value, data []byte, pos syntax.Pos) Value {
	p := dst
	for p.T == VRef || p.T == VBox {
		p = derefOnce(p)
	}
	switch p.T {
	case VVec:
		l := p.List()
		l.E = append(l.E, byteVals(data)...)
		return okV(unitV)
	case VNative:
		switch n := p.R.(type) {
		case *StdioObj:
			if n.isErr() {
				in.writeErr(string(data))
			} else {
				in.writeOut(string(data))
			}
			return okV(unitV)
		case *BufWriterObj:
			n.write(in, data, pos)
			return okV(unitV)
		case *FileObj:
			if _, err := n.f.Write(data); err != nil {
				return in.fsErr(err)
			}
			return okV(unitV)
		case *CursorObj:
			if n.write(in, data) < len(data) {
				return errV2(in.ioErr("WriteZero", "failed to write whole buffer"))
			}
			return okV(unitV)
		case *EmptyObj:
			return okV(unitV)
		case derefer:
			return in.ioWriteAll(*n.derefPlace(), data, pos)
		}
	}
	// User types implementing io::Write.
	self := dst
	if self.T != VRef {
		self = refTo(self)
	}
	if m := in.tryLookupMethod(self, "write_all"); m != nil && m.native == nil {
		return in.invokeMethod(m, self, []Value{refTo(sliceV(byteVals(data), false))}, nil, pos)
	}
	m := in.lookupMethod(self, "write", pos)
	for len(data) > 0 {
		r := in.invokeMethod(m, self, []Value{refTo(sliceV(byteVals(data), false))}, nil, pos)
		if r.T == VEnum && r.Enum().V == 1 {
			return r
		}
		n := r.Enum().F[0].Int()
		if n == 0 {
			return errV2(in.ioErr("WriteZero", "failed to write whole buffer"))
		}
		data = data[n:]
	}
	return okV(unitV)
}

func derefOnce(v Value) Value {
	switch v.T {
	case VRef:
		return *v.Ref()
	case VBox:
		return v.R.(*Box).V
	}
	return v
}

// rsrc is the byte source behind stdin, BufReader, Cursor and &[u8] readers.
type rsrc interface {
	Read(p []byte) (int, error)
	ReadByte() (byte, error)
	ReadBytes(delim byte) ([]byte, error)
	ReadString(delim byte) (string, error)
}

// readerOf returns the byte source behind a Read/BufRead receiver place.
func (in *Interp) readerOf(recv *Value) rsrc {
	p := recv
	for p.T == VRef {
		p = p.Ref()
	}
	switch p.T {
	case VNative:
		switch n := p.R.(type) {
		case *BufReaderObj:
			return n.r
		case *FileObj:
			return &fileSrc{f: n.f}
		case *CursorObj:
			return &memSrc{in: in, cur: n}
		case *EmptyObj:
			return &memSrc{in: in}
		}
	case VSlice, VArray, VVec:
		return &memSrc{in: in, place: p}
	}
	return in.g.Stdin
}

// memSrc reads from an in-memory byte source: a Cursor, or a `&[u8]` slice
// whose place is advanced as bytes are consumed.
type memSrc struct {
	in    *Interp
	cur   *CursorObj
	place *Value
}

func (m *memSrc) rem() []byte {
	switch {
	case m.cur != nil:
		b := m.in.ioBytes(m.cur.inner, syntax.Pos{})
		if m.cur.pos >= uint64(len(b)) {
			return nil
		}
		return b[m.cur.pos:]
	case m.place != nil:
		return m.in.ioBytes(*m.place, syntax.Pos{})
	}
	return nil
}

func (m *memSrc) advance(n int) {
	switch {
	case m.cur != nil:
		m.cur.pos += uint64(n)
	case m.place != nil && m.place.T == VSlice:
		l := m.place.List()
		*m.place = sliceV(l.E[n:], false)
	}
}

func (m *memSrc) Read(p []byte) (int, error) {
	r := m.rem()
	if len(r) == 0 && len(p) > 0 {
		return 0, io.EOF
	}
	n := copy(p, r)
	m.advance(n)
	return n, nil
}

func (m *memSrc) ReadByte() (byte, error) {
	r := m.rem()
	if len(r) == 0 {
		return 0, io.EOF
	}
	m.advance(1)
	return r[0], nil
}

func (m *memSrc) ReadBytes(delim byte) ([]byte, error) {
	r := m.rem()
	if i := bytes.IndexByte(r, delim); i >= 0 {
		m.advance(i + 1)
		return r[:i+1], nil
	}
	m.advance(len(r))
	return r, io.EOF
}

func (m *memSrc) ReadString(delim byte) (string, error) {
	b, err := m.ReadBytes(delim)
	return string(b), err
}

func readLine(r rsrc) (string, bool) {
	s, err := r.ReadString('\n')
	if err != nil && s == "" {
		return "", false
	}
	return s, true
}

// CursorObj is io::Cursor<T> over a Vec<u8>, &[u8], array or string.
type CursorObj struct {
	inner Value
	pos   uint64
}

func (*CursorObj) TypeName() string { return "Cursor" }

func (c *CursorObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	debugStructLike(in, sb, st, pos, "Cursor", []string{"inner", "pos"}, []Value{c.inner, uintV(U64, c.pos)})
}

// write stores data at the cursor position, growing a Vec<u8> as needed;
// a slice or array inner is fixed-size, so writing stops at its end. It
// returns the number of bytes written.
func (c *CursorObj) write(in *Interp, data []byte) int {
	inner := c.inner
	for inner.T == VRef || inner.T == VBox {
		inner = deref(inner)
	}
	l := inner.List()
	if inner.T != VVec {
		if c.pos >= uint64(len(l.E)) {
			return 0
		}
		n := min(uint64(len(data)), uint64(len(l.E))-c.pos)
		for i := uint64(0); i < n; i++ {
			l.E[c.pos+i] = uintV(U8, uint64(data[i]))
		}
		c.pos += n
		return int(n)
	}
	for uint64(len(l.E)) < c.pos {
		l.E = append(l.E, uintV(U8, 0))
	}
	for _, b := range data {
		v := uintV(U8, uint64(b))
		if c.pos < uint64(len(l.E)) {
			l.E[c.pos] = v
		} else {
			l.E = append(l.E, v)
		}
		c.pos++
	}
	return len(data)
}

// EmptyObj is io::empty() (a reader) and io::sink() (a writer).
type EmptyObj struct{ sink bool }

func (e *EmptyObj) TypeName() string {
	if e.sink {
		return "Sink"
	}
	return "Empty"
}

func (e *EmptyObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString(e.TypeName())
}

// userReader adapts a user type implementing io::Read to a Go io.Reader.
type userReader struct {
	in  *Interp
	src Value
}

func (u *userReader) Read(p []byte) (int, error) {
	self := u.src
	if self.T != VRef {
		self = refTo(self)
	}
	m := u.in.lookupMethod(self, "read", syntax.Pos{})
	buf := arrayV(byteVals(make([]byte, len(p))))
	r := u.in.invokeMethod(m, self, []Value{refV(&buf, true)}, nil, syntax.Pos{})
	if r.T != VEnum || r.Enum().V != 0 {
		return 0, io.ErrUnexpectedEOF
	}
	n := r.Enum().F[0].Int()
	if n == 0 && len(p) > 0 {
		return 0, io.EOF
	}
	for i, v := range buf.List().E[:n] {
		p[i] = byte(v.N)
	}
	return n, nil
}

func init() {
	nativeTypeSpecs = append(nativeTypeSpecs, []typeSpec{
		{"io", "StderrLock", nil},
		{"io", "Cursor", []string{"T"}},
		{"io", "Sink", nil},
		{"io", "Empty", nil},
		{"env", "Args", nil},
		{"fs", "Metadata", nil},
		{"fs", "Permissions", nil},
	}...)

	// io::Error
	assocFns("Error", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&IoError{kind: args[0], msg: args[1], cust: true})
		},
		"other": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&IoError{kind: in.mkVariant("io", "ErrorKind", "Other"), msg: args[0], cust: true})
		},
		"from": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&IoError{kind: args[0]})
		},
	})
	methods("Error", map[string]NativeMethod{
		"kind": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*IoError).kind
		},
		"raw_os_error": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return noneV() },
		"get_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := recv.R.(*IoError)
			if !e.cust {
				return noneV()
			}
			return someV(refTo(e.msg))
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			e := recv.R.(*IoError)
			if !e.cust {
				return noneV()
			}
			return someV(boxV(e.msg))
		},
		"to_string": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return stringV(in.displayString(*recv))
		},
	})

	// stdin / stdout / stderr
	freeFns["std::io::stdin"] = func(in *Interp, args []Value, want *Ty) Value { return nativeV(&StdioObj{name: "Stdin"}) }
	freeFns["std::io::stdout"] = func(in *Interp, args []Value, want *Ty) Value { return nativeV(&StdioObj{name: "Stdout"}) }
	freeFns["std::io::stderr"] = func(in *Interp, args []Value, want *Ty) Value { return nativeV(&StdioObj{name: "Stderr"}) }
	freeFns["std::io::read_to_string"] = func(in *Interp, args []Value, want *Ty) Value {
		src := peelPointers(args[0])
		r := in.readerOf(&src)
		b, _ := io.ReadAll(r)
		return okV(stringBV(b))
	}

	readMethods := map[string]NativeMethod{
		"read_line": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			s, ok := readLine(in.readerOf(recv))
			if !ok {
				return okV(usizeV(0))
			}
			sb := strPlace(args[0])
			sb.B = append(sb.B, s...)
			return okV(usizeV(len(s)))
		},
		"lines": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := in.readerOf(recv)
			return iterV(&funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
				s, ok := readLine(r)
				if !ok {
					return Value{}, false
				}
				s = strings.TrimSuffix(s, "\n")
				s = strings.TrimSuffix(s, "\r")
				return okV(stringV(s)), true
			}})
		},
		"read_to_string": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b, _ := io.ReadAll(in.readerOf(recv))
			sb := strPlace(args[0])
			sb.B = append(sb.B, b...)
			return okV(usizeV(len(b)))
		},
		"read_to_end": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b, _ := io.ReadAll(in.readerOf(recv))
			l := vecPlace(args[0])
			l.E = append(l.E, byteVals(b)...)
			return okV(usizeV(len(b)))
		},
		"read": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := vecPlace(args[0])
			buf := make([]byte, len(l.E))
			n, _ := in.readerOf(recv).Read(buf)
			for i := 0; i < n; i++ {
				l.E[i] = uintV(U8, uint64(buf[i]))
			}
			return okV(usizeV(n))
		},
		"read_exact": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			l := vecPlace(args[0])
			buf := make([]byte, len(l.E))
			if _, err := io.ReadFull(in.readerOf(recv), buf); err != nil {
				return errV2(in.ioErr("UnexpectedEof", "failed to fill whole buffer"))
			}
			for i := range buf {
				l.E[i] = uintV(U8, uint64(buf[i]))
			}
			return okV(unitV)
		},
		"read_until": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			delim := byte(deref(args[0]).N)
			b, _ := in.readerOf(recv).ReadBytes(delim)
			l := vecPlace(args[1])
			l.E = append(l.E, byteVals(b)...)
			return okV(usizeV(len(b)))
		},
		"bytes": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := in.readerOf(recv)
			return iterV(&funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
				b, err := r.ReadByte()
				if err != nil {
					return Value{}, false
				}
				return okV(uintV(U8, uint64(b))), true
			}})
		},
		"by_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return refV(recv, true) },
	}
	bufExtra := map[string]NativeMethod{
		"split": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r := in.readerOf(recv)
			delim := byte(deref(args[0]).N)
			return iterV(&funcIter{next: func(in *Interp, want *Ty) (Value, bool) {
				b, err := r.ReadBytes(delim)
				if err != nil && len(b) == 0 {
					return Value{}, false
				}
				if len(b) > 0 && b[len(b)-1] == delim {
					b = b[:len(b)-1]
				}
				return okV(vecV(byteVals(b))), true
			}})
		},
	}
	readAdapt := map[string]NativeMethod{
		"take": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			lim := io.LimitReader(in.readerOf(recv), int64(deref(args[0]).N))
			return nativeV(&BufReaderObj{r: bufio.NewReader(lim), inner: unitV})
		},
		"chain": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			other := args[0]
			mr := io.MultiReader(in.readerOf(recv), in.readerOf(&other))
			return nativeV(&BufReaderObj{r: bufio.NewReader(mr), inner: unitV})
		},
	}
	for _, n := range []string{"Stdin", "StdinLock", "BufReader", "Cursor", "Empty", "File", "slice"} {
		methods(n, readMethods)
		methods(n, readAdapt)
	}
	for _, n := range []string{"Stdin", "StdinLock", "BufReader"} {
		methods(n, bufExtra)
	}
	methods("Stdin", map[string]NativeMethod{
		"lock": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&StdioObj{name: "StdinLock"})
		},
	})
	for _, n := range []string{"Stdin", "StdinLock", "Stdout", "StdoutLock", "Stderr", "StderrLock", "File"} {
		methods(n, map[string]NativeMethod{"is_terminal": stdIsTerminal})
	}
	assocFns("BufReader", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(in.newBufReader(args[0]))
		},
		"with_capacity": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(in.newBufReader(args[1]))
		},
	})
	methods("BufReader", map[string]NativeMethod{
		"get_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refTo(recv.R.(*BufReaderObj).inner)
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*BufReaderObj).inner
		},
	})

	writeMethods := map[string]NativeMethod{
		"write_all": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.ioWriteAll(*recv, in.ioBytes(args[0], c.pos), c.pos)
		},
		"write": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := in.ioBytes(args[0], c.pos)
			in.ioWriteAll(*recv, b, c.pos)
			return okV(usizeV(len(b)))
		},
		"write_fmt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.ioWriteAll(*recv, []byte(argumentsText(in, args[0], c.pos)), c.pos)
		},
		"flush": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if w, ok := recv.R.(*BufWriterObj); ok && recv.T == VNative {
				w.flushBuf(in)
				return in.ioFlush(w.inner)
			}
			return okV(unitV)
		},
		"by_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return refV(recv, true) },
	}
	for _, n := range []string{"Stdout", "StdoutLock", "Stderr", "StderrLock", "BufWriter", "Cursor", "Sink", "File"} {
		methods(n, writeMethods)
	}
	freeFns["std::io::sink"] = func(in *Interp, args []Value, want *Ty) Value { return nativeV(&EmptyObj{sink: true}) }
	freeFns["std::io::empty"] = func(in *Interp, args []Value, want *Ty) Value { return nativeV(&EmptyObj{}) }
	assocFns("Cursor", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value { return nativeV(&CursorObj{inner: args[0]}) },
	})
	methods("Cursor", map[string]NativeMethod{
		"position": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U64, recv.R.(*CursorObj).pos)
		},
		"set_position": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*CursorObj).pos = deref(args[0]).N
			return unitV
		},
		"get_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refTo(recv.R.(*CursorObj).inner)
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&recv.R.(*CursorObj).inner, true)
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return recv.R.(*CursorObj).inner
		},
		"seek": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			cur := recv.R.(*CursorObj)
			sf := unwrapRefs(args[0]).Enum()
			off := deref(sf.F[0])
			var base int64
			switch sf.Def.Variants[sf.V].Name {
			case "Start":
				base = 0
			case "End":
				base = int64(len(in.ioBytes(cur.inner, c.pos)))
			default:
				base = int64(cur.pos)
			}
			n := base + off.Int64()
			if n < 0 {
				return errV2(in.ioErr("InvalidInput", "invalid seek to a negative or overflowing position"))
			}
			cur.pos = uint64(n)
			return okV(uintV(U64, cur.pos))
		},
		"rewind": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*CursorObj).pos = 0
			return okV(unitV)
		},
		"write": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return okV(usizeV(recv.R.(*CursorObj).write(in, in.ioBytes(args[0], c.pos))))
		},
		"fill_buf": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			cur := recv.R.(*CursorObj)
			data := in.ioBytes(cur.inner, c.pos)
			start := min(cur.pos, uint64(len(data)))
			return okV(sliceV(strBytesList(string(data[start:])), false))
		},
		"consume": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*CursorObj).pos += deref(args[0]).N
			return unitV
		},
	})
	methods("Cursor", bufExtra)
	methods("Stdout", map[string]NativeMethod{
		"lock": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&StdioObj{name: "StdoutLock"})
		},
	})
	methods("Stderr", map[string]NativeMethod{
		"lock": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&StdioObj{name: "StderrLock"})
		},
	})
	assocFns("BufWriter", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&BufWriterObj{inner: args[0], cap: 8192})
		},
		"with_capacity": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&BufWriterObj{inner: args[1], cap: args[0].Int()})
		},
	})
	methods("BufWriter", map[string]NativeMethod{
		"get_ref": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refTo(recv.R.(*BufWriterObj).inner)
		},
		"get_mut": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refV(&recv.R.(*BufWriterObj).inner, true)
		},
		"buffer": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return refTo(sliceV(byteVals(recv.R.(*BufWriterObj).buf), false))
		},
		"into_inner": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			w := recv.R.(*BufWriterObj)
			w.flushBuf(in)
			w.dead = true
			return okV(w.inner)
		},
	})

	// io::Write for Vec<u8>
	methods("Vec", map[string]NativeMethod{
		"write_all": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.ioWriteAll(*recv, in.ioBytes(args[0], c.pos), c.pos)
		},
		"write": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			b := in.ioBytes(args[0], c.pos)
			in.ioWriteAll(*recv, b, c.pos)
			return okV(usizeV(len(b)))
		},
		"write_fmt": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.ioWriteAll(*recv, []byte(argumentsText(in, args[0], c.pos)), c.pos)
		},
		"flush": func(in *Interp, recv *Value, args []Value, c *callCtx) Value { return okV(unitV) },
	})

	// write_all for user types implementing io::Write.
	universalExtra["write_all"] = func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
		return in.ioWriteAll(refV(recv, true), in.ioBytes(args[0], c.pos), c.pos)
	}

	initEnv()
	initFs()
	initTime()
}

// ioFlush flushes a writer (BufWriter chains, user types).
func (in *Interp) ioFlush(dst Value) Value {
	p := dst
	for p.T == VRef || p.T == VBox {
		p = derefOnce(p)
	}
	if p.T == VNative {
		if w, ok := p.R.(*BufWriterObj); ok {
			w.flushBuf(in)
			return in.ioFlush(w.inner)
		}
		return okV(unitV)
	}
	if p.T == VStruct || p.T == VEnum {
		self := dst
		if self.T != VRef {
			self = refTo(self)
		}
		if m := in.tryLookupMethod(self, "flush"); m != nil {
			return in.invokeMethod(m, self, nil, nil, syntax.Pos{})
		}
	}
	return okV(unitV)
}

// newBufReader wraps stdin or an in-memory byte source.
func (in *Interp) newBufReader(src Value) *BufReaderObj {
	p := peelRefsOnly(src)
	switch p.T {
	case VNative:
		switch n := p.R.(type) {
		case *StdioObj:
			return &BufReaderObj{r: in.g.Stdin, inner: src}
		case *BufReaderObj:
			return &BufReaderObj{r: n.r, inner: src}
		case *FileObj:
			return &BufReaderObj{r: bufio.NewReader(n.f), inner: src}
		case *CursorObj:
			return &BufReaderObj{r: bufio.NewReader(&memSrc{in: in, cur: n}), inner: src}
		case *EmptyObj:
			return &BufReaderObj{r: bufio.NewReader(bytes.NewReader(nil)), inner: src}
		}
	case VStruct, VEnum:
		return &BufReaderObj{r: bufio.NewReader(&userReader{in: in, src: src}), inner: src}
	}
	return &BufReaderObj{r: bufio.NewReader(bytes.NewReader(in.ioBytes(src, syntax.Pos{}))), inner: src}
}

func peelRefsOnly(v Value) Value {
	for v.T == VRef || v.T == VBox {
		v = derefOnce(v)
	}
	return v
}

// ---------------------------------------------------------------------------
// std::env

func initEnv() {
	freeFns["std::env::args"] = func(in *Interp, args []Value, want *Ty) Value {
		vals := make([]Value, len(in.g.Args))
		for i, a := range in.g.Args {
			vals[i] = stringV(a)
		}
		return iterV(newSliceIter(vals, iterValue))
	}
	freeFns["std::env::var"] = func(in *Interp, args []Value, want *Ty) Value {
		name := deref(args[0]).Str()
		if v, ok := os.LookupEnv(name); ok {
			return okV(stringV(v))
		}
		return errV2(in.mkVariant("env", "VarError", "NotPresent"))
	}
	freeFns["std::env::var_os"] = func(in *Interp, args []Value, want *Ty) Value {
		if v, ok := os.LookupEnv(deref(args[0]).Str()); ok {
			return someV(stringV(v))
		}
		return noneV()
	}
	freeFns["std::env::set_var"] = func(in *Interp, args []Value, want *Ty) Value {
		os.Setenv(deref(args[0]).Str(), deref(args[1]).Str())
		return unitV
	}
	freeFns["std::env::remove_var"] = func(in *Interp, args []Value, want *Ty) Value {
		os.Unsetenv(deref(args[0]).Str())
		return unitV
	}
	freeFns["std::env::vars"] = func(in *Interp, args []Value, want *Ty) Value {
		var vals []Value
		for _, kv := range os.Environ() {
			k, v, _ := strings.Cut(kv, "=")
			vals = append(vals, tupleV(stringV(k), stringV(v)))
		}
		return iterV(newSliceIter(vals, iterValue))
	}
	freeFns["std::env::vars_os"] = freeFns["std::env::vars"]
	freeFns["std::env::temp_dir"] = func(in *Interp, args []Value, want *Ty) Value {
		return nativeV(&PathObj{S: os.TempDir(), owned: true})
	}
	freeFns["std::env::current_dir"] = func(in *Interp, args []Value, want *Ty) Value {
		wd, err := os.Getwd()
		if err != nil {
			return in.fsErr(err)
		}
		return okV(nativeV(&PathObj{S: wd, owned: true}))
	}
}

// ---------------------------------------------------------------------------
// std::fs

// FileObj is std::fs::File backed by *os.File.
type FileObj struct {
	f           *os.File
	read, write bool // access mode, for Debug
}

func (*FileObj) TypeName() string { return "File" }

// debug prints std's (Linux) `File { fd: 3, path: "/tmp/x", read: true, write: false }`,
// the path resolved as readlink of /proc/self/fd does.
func (f *FileObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	p := f.f.Name()
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	debugStructLike(in, sb, st, pos, "File", []string{"fd", "path", "read", "write"},
		[]Value{intV(I32, int64(f.f.Fd())), strV(p), boolV(f.read), boolV(f.write)})
}

// fileSrc adapts *os.File to rsrc without over-reading past requested bytes.
type fileSrc struct {
	f *os.File
}

func (s *fileSrc) Read(p []byte) (int, error) { return s.f.Read(p) }
func (s *fileSrc) ReadByte() (byte, error) {
	var b [1]byte
	n, err := s.f.Read(b[:])
	if n == 0 {
		if err == nil {
			err = io.EOF
		}
		return 0, err
	}
	return b[0], nil
}
func (s *fileSrc) ReadBytes(delim byte) ([]byte, error) {
	var out []byte
	for {
		b, err := s.ReadByte()
		if err != nil {
			return out, err
		}
		out = append(out, b)
		if b == delim {
			return out, nil
		}
	}
}
func (s *fileSrc) ReadString(delim byte) (string, error) {
	b, err := s.ReadBytes(delim)
	return string(b), err
}

// MetadataObj is std::fs::Metadata.
type MetadataObj struct {
	info os.FileInfo
}

func (*MetadataObj) TypeName() string { return "Metadata" }

func (m *MetadataObj) clone(in *Interp, pos syntax.Pos) Value {
	return nativeV(&MetadataObj{info: m.info})
}

func (m *MetadataObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sb.WriteString("Metadata { .. }")
}

// rawMode is the stat st_mode bits of fi (Go's FileMode renumbers them).
func rawMode(fi os.FileInfo) uint32 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint32(st.Mode)
	}
	return uint32(fi.Mode().Perm())
}

// PermissionsObj is std::fs::Permissions: unix mode bits.
type PermissionsObj struct {
	mode uint32
}

func (*PermissionsObj) TypeName() string { return "Permissions" }

func (p *PermissionsObj) clone(in *Interp, pos syntax.Pos) Value {
	return nativeV(&PermissionsObj{mode: p.mode})
}

func (p *PermissionsObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := unwrapRefs(other).R.(*PermissionsObj)
	if !ok {
		return false, false
	}
	return p.mode == o.mode, true
}

func fsPath(v Value) string {
	v = deref(v)
	if v.T == VEnum && v.Enum().Def.Name == "Cow" && len(v.Enum().F) == 1 {
		v = deref(v.Enum().F[0])
	}
	return pathArg(v)
}

func (in *Interp) fsErr(err error) Value {
	kind := "Other"
	switch {
	case errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT):
		kind = "NotFound"
	case errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM):
		kind = "PermissionDenied"
	case errors.Is(err, os.ErrExist) || errors.Is(err, syscall.EEXIST):
		kind = "AlreadyExists"
	case errors.Is(err, os.ErrInvalid) || errors.Is(err, syscall.EINVAL):
		kind = "InvalidInput"
	case errors.Is(err, syscall.EINTR):
		kind = "Interrupted"
	}
	return errV2(in.ioErr(kind, err.Error()))
}

func initFs() {
	assocFns("File", map[string]NativeFn{
		"open": func(in *Interp, args []Value, want *Ty) Value {
			f, err := os.Open(fsPath(args[0]))
			if err != nil {
				return in.fsErr(err)
			}
			return okV(nativeV(&FileObj{f: f, read: true}))
		},
		"create": func(in *Interp, args []Value, want *Ty) Value {
			f, err := os.Create(fsPath(args[0]))
			if err != nil {
				return in.fsErr(err)
			}
			return okV(nativeV(&FileObj{f: f, write: true}))
		},
		"create_new": func(in *Interp, args []Value, want *Ty) Value {
			f, err := os.OpenFile(fsPath(args[0]), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666)
			if err != nil {
				return in.fsErr(err)
			}
			return okV(nativeV(&FileObj{f: f, read: true, write: true}))
		},
	})
	methods("File", map[string]NativeMethod{
		"metadata": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			fi, err := recv.R.(*FileObj).f.Stat()
			if err != nil {
				return in.fsErr(err)
			}
			return okV(nativeV(&MetadataObj{info: fi}))
		},
		"sync_all": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if err := recv.R.(*FileObj).f.Sync(); err != nil {
				return in.fsErr(err)
			}
			return okV(unitV)
		},
		"sync_data": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if err := recv.R.(*FileObj).f.Sync(); err != nil {
				return in.fsErr(err)
			}
			return okV(unitV)
		},
		"set_len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if err := recv.R.(*FileObj).f.Truncate(int64(deref(args[0]).N)); err != nil {
				return in.fsErr(err)
			}
			return okV(unitV)
		},
		"seek": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			sf := deref(args[0]).Enum()
			var off int64
			var whence int
			switch sf.V {
			case 0: // Start(u64)
				off, whence = int64(sf.F[0].N), io.SeekStart
			case 1: // End(i64)
				off, whence = sf.F[0].Int64(), io.SeekEnd
			case 2: // Current(i64)
				off, whence = sf.F[0].Int64(), io.SeekCurrent
			}
			n, err := recv.R.(*FileObj).f.Seek(off, whence)
			if err != nil {
				return in.fsErr(err)
			}
			return okV(uintV(U64, uint64(n)))
		},
		"rewind": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			if _, err := recv.R.(*FileObj).f.Seek(0, io.SeekStart); err != nil {
				return in.fsErr(err)
			}
			return okV(unitV)
		},
		"stream_position": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			n, err := recv.R.(*FileObj).f.Seek(0, io.SeekCurrent)
			if err != nil {
				return in.fsErr(err)
			}
			return okV(uintV(U64, uint64(n)))
		},
	})
	freeFns["std::fs::read_to_string"] = func(in *Interp, args []Value, want *Ty) Value {
		b, err := os.ReadFile(fsPath(args[0]))
		if err != nil {
			return in.fsErr(err)
		}
		if !utf8.Valid(b) {
			return errV2(in.ioErr("InvalidData", "stream did not contain valid UTF-8"))
		}
		return okV(stringBV(b))
	}
	freeFns["std::fs::read"] = func(in *Interp, args []Value, want *Ty) Value {
		b, err := os.ReadFile(fsPath(args[0]))
		if err != nil {
			return in.fsErr(err)
		}
		return okV(vecV(byteVals(b)))
	}
	freeFns["std::fs::write"] = func(in *Interp, args []Value, want *Ty) Value {
		p := fsPath(args[0])
		data := in.ioBytes(args[1], in.callPos)
		if err := os.WriteFile(p, data, 0o666); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}
	freeFns["std::fs::exists"] = func(in *Interp, args []Value, want *Ty) Value {
		_, err := os.Stat(fsPath(args[0]))
		if err == nil {
			return okV(boolV(true))
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return okV(boolV(false))
		}
		return in.fsErr(err)
	}
	freeFns["std::fs::remove_file"] = func(in *Interp, args []Value, want *Ty) Value {
		if err := syscall.Unlink(fsPath(args[0])); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}
	freeFns["std::fs::remove_dir"] = func(in *Interp, args []Value, want *Ty) Value {
		if err := syscall.Rmdir(fsPath(args[0])); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}
	freeFns["std::fs::remove_dir_all"] = func(in *Interp, args []Value, want *Ty) Value {
		p := fsPath(args[0])
		fi, err := os.Lstat(p)
		if err != nil {
			return in.fsErr(err)
		}
		if !fi.IsDir() {
			return errV2(in.ioErr("Other", "not a directory"))
		}
		if err := os.RemoveAll(p); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}
	freeFns["std::fs::create_dir"] = func(in *Interp, args []Value, want *Ty) Value {
		if err := os.Mkdir(fsPath(args[0]), 0o777); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}
	freeFns["std::fs::create_dir_all"] = func(in *Interp, args []Value, want *Ty) Value {
		p := fsPath(args[0])
		if p == "" {
			return okV(unitV)
		}
		if err := os.MkdirAll(p, 0o777); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}
	freeFns["std::fs::copy"] = func(in *Interp, args []Value, want *Ty) Value {
		from, to := fsPath(args[0]), fsPath(args[1])
		src, err := os.Open(from)
		if err != nil {
			return in.fsErr(err)
		}
		defer src.Close()
		fi, err := src.Stat()
		if err != nil {
			return in.fsErr(err)
		}
		if !fi.Mode().IsRegular() {
			return errV2(in.ioErr("InvalidInput", "the source path is neither a regular file nor a symlink to a regular file"))
		}
		dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fi.Mode().Perm())
		if err != nil {
			return in.fsErr(err)
		}
		n, err := io.Copy(dst, src)
		cerr := dst.Close()
		if err != nil {
			return in.fsErr(err)
		}
		if cerr != nil {
			return in.fsErr(cerr)
		}
		return okV(uintV(U64, uint64(n)))
	}
	freeFns["std::fs::rename"] = func(in *Interp, args []Value, want *Ty) Value {
		if err := os.Rename(fsPath(args[0]), fsPath(args[1])); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}
	freeFns["std::fs::canonicalize"] = func(in *Interp, args []Value, want *Ty) Value {
		resolved, err := filepath.EvalSymlinks(fsPath(args[0]))
		if err != nil {
			return in.fsErr(err)
		}
		abs, err := filepath.Abs(resolved)
		if err != nil {
			return in.fsErr(err)
		}
		return okV(nativeV(&PathObj{S: abs, owned: true}))
	}
	freeFns["std::fs::metadata"] = func(in *Interp, args []Value, want *Ty) Value {
		fi, err := os.Stat(fsPath(args[0]))
		if err != nil {
			return in.fsErr(err)
		}
		return okV(nativeV(&MetadataObj{info: fi}))
	}
	freeFns["std::fs::symlink_metadata"] = func(in *Interp, args []Value, want *Ty) Value {
		fi, err := os.Lstat(fsPath(args[0]))
		if err != nil {
			return in.fsErr(err)
		}
		return okV(nativeV(&MetadataObj{info: fi}))
	}

	methods("Metadata", map[string]NativeMethod{
		"is_file": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*MetadataObj).info.Mode().IsRegular())
		},
		"is_dir": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*MetadataObj).info.IsDir())
		},
		"is_symlink": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*MetadataObj).info.Mode()&os.ModeSymlink != 0)
		},
		"len": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U64, uint64(recv.R.(*MetadataObj).info.Size()))
		},
		"permissions": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return nativeV(&PermissionsObj{mode: rawMode(recv.R.(*MetadataObj).info)})
		},
		"mode": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U32, uint64(rawMode(recv.R.(*MetadataObj).info)))
		},
	})
	methods("Permissions", map[string]NativeMethod{
		// unix: no write bit for anyone.
		"readonly": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return boolV(recv.R.(*PermissionsObj).mode&0o222 == 0)
		},
		"set_readonly": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			p := recv.R.(*PermissionsObj)
			if deref(args[0]).N != 0 {
				p.mode &^= 0o222
			} else {
				p.mode |= 0o222
			}
			return unitV
		},
		"mode": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U32, uint64(recv.R.(*PermissionsObj).mode))
		},
		"set_mode": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			recv.R.(*PermissionsObj).mode = uint32(deref(args[0]).N)
			return unitV
		},
	})
	assocFns("Permissions", map[string]NativeFn{
		"from_mode": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&PermissionsObj{mode: uint32(deref(args[0]).N)})
		},
	})
	freeFns["std::fs::set_permissions"] = func(in *Interp, args []Value, want *Ty) Value {
		if err := os.Chmod(fsPath(args[0]), os.FileMode(deref(args[1]).R.(*PermissionsObj).mode&0o777)); err != nil {
			return in.fsErr(err)
		}
		return okV(unitV)
	}

	pathFsMethods := map[string]NativeMethod{
		"exists": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			_, err := os.Stat(recv.R.(*PathObj).S)
			return boolV(err == nil)
		},
		"is_file": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			fi, err := os.Stat(recv.R.(*PathObj).S)
			return boolV(err == nil && fi.Mode().IsRegular())
		},
		"is_dir": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			fi, err := os.Stat(recv.R.(*PathObj).S)
			return boolV(err == nil && fi.IsDir())
		},
		"metadata": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			fi, err := os.Stat(recv.R.(*PathObj).S)
			if err != nil {
				return in.fsErr(err)
			}
			return okV(nativeV(&MetadataObj{info: fi}))
		},
	}
	methods("Path", pathFsMethods)
	methods("PathBuf", pathFsMethods)
}

// ---------------------------------------------------------------------------
// std::time

// DurationObj is std::time::Duration (immutable).
type DurationObj struct {
	secs  uint64
	nanos uint32
}

func (*DurationObj) TypeName() string { return "Duration" }

func mkDuration(secs uint64, nanos uint32) Value {
	return nativeV(&DurationObj{secs: secs + uint64(nanos/1e9), nanos: nanos % 1e9})
}

func durFromGo(d time.Duration) Value {
	if d < 0 {
		d = 0
	}
	return mkDuration(uint64(d/time.Second), uint32(d%time.Second))
}

func (d *DurationObj) goDur() time.Duration {
	if d.secs > uint64(math.MaxInt64/int64(time.Second))-1 {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(d.secs)*time.Second + time.Duration(d.nanos)
}

func (d *DurationObj) totalNanos() *big.Int {
	b := new(big.Int).SetUint64(d.secs)
	b.Mul(b, big.NewInt(1e9))
	return b.Add(b, big.NewInt(int64(d.nanos)))
}

func asDuration(v Value) *DurationObj {
	v = peelPointers(v)
	return v.R.(*DurationObj)
}

func (d *DurationObj) less(o *DurationObj) bool {
	return d.secs < o.secs || d.secs == o.secs && d.nanos < o.nanos
}

func (d *DurationObj) add(o *DurationObj) (*DurationObj, bool) {
	secs := d.secs + o.secs
	if secs < d.secs {
		return nil, false
	}
	nanos := d.nanos + o.nanos
	if nanos >= 1e9 {
		nanos -= 1e9
		secs++
		if secs == 0 {
			return nil, false
		}
	}
	return &DurationObj{secs, nanos}, true
}

func (d *DurationObj) sub(o *DurationObj) (*DurationObj, bool) {
	if d.less(o) {
		return nil, false
	}
	secs := d.secs - o.secs
	var nanos uint32
	if d.nanos >= o.nanos {
		nanos = d.nanos - o.nanos
	} else {
		secs--
		nanos = d.nanos + 1e9 - o.nanos
	}
	return &DurationObj{secs, nanos}, true
}

func (d *DurationObj) mulInt(n uint64) (*DurationObj, bool) {
	total := new(big.Int).Mul(d.totalNanos(), new(big.Int).SetUint64(n))
	return durFromBig(total)
}

func durFromBig(b *big.Int) (*DurationObj, bool) {
	q, r := new(big.Int).QuoRem(b, big.NewInt(1e9), new(big.Int))
	if !q.IsUint64() {
		return nil, false
	}
	return &DurationObj{q.Uint64(), uint32(r.Uint64())}, true
}

func (d *DurationObj) secsF64() float64 { return float64(d.secs) + float64(d.nanos)/1e9 }

func (d *DurationObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := peelPointers(other).R.(*DurationObj)
	if !ok {
		return false, false
	}
	return d.secs == o.secs && d.nanos == o.nanos, true
}

func (d *DurationObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	o := asDuration(other)
	switch {
	case d.less(o):
		return -1, true
	case o.less(d):
		return 1, true
	}
	return 0, true
}

func (d *DurationObj) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString("dur" + strconv.FormatUint(d.secs, 10) + "." + strconv.Itoa(int(d.nanos)))
}

func (d *DurationObj) operator(in *Interp, op string, rhs Value, pos syntax.Pos) (Value, bool) {
	rv := peelPointers(rhs)
	switch op {
	case "+", "-":
		o, ok := rv.R.(*DurationObj)
		if !ok {
			return Value{}, false
		}
		var r *DurationObj
		if op == "+" {
			r, ok = d.add(o)
			if !ok {
				in.panicf(pos, "overflow when adding durations")
			}
		} else {
			r, ok = d.sub(o)
			if !ok {
				in.panicf(pos, "overflow when subtracting durations")
			}
		}
		return nativeV(r), true
	case "*":
		if rv.T == VInt {
			r, ok := d.mulInt(uint64(rv.Int64()))
			if !ok {
				in.panicf(pos, "overflow when multiplying duration by scalar")
			}
			return nativeV(r), true
		}
	case "/":
		if rv.T == VInt {
			n := uint64(rv.Int64())
			if n == 0 {
				in.panicf(pos, "divide by zero error when dividing duration by scalar")
			}
			q := new(big.Int).Quo(d.totalNanos(), new(big.Int).SetUint64(n))
			r, _ := durFromBig(q)
			return nativeV(r), true
		}
	}
	return Value{}, false
}

func (d *DurationObj) clone(in *Interp, pos syntax.Pos) Value { return nativeV(d) }

// fmtDecimal mirrors core::time::Duration's Debug formatting.
func fmtDecimal(sb *strings.Builder, st *fmtState, integer uint64, frac uint32, divisor uint32, prefix, postfix string) {
	var buf [9]byte
	for i := range buf {
		buf[i] = '0'
	}
	pos := 0
	end := 9
	if st.prec >= 0 {
		end = min(st.prec, 9)
	}
	for frac > 0 && pos < end {
		buf[pos] = '0' + byte(frac/divisor)
		frac %= divisor
		divisor /= 10
		pos++
	}
	intStr := strconv.FormatUint(integer, 10)
	if frac > 0 && frac >= divisor*5 {
		roundUp := true
		if frac == divisor*5 {
			// ties round to even
			last := byte(0)
			if pos > 0 {
				last = buf[pos-1] - '0'
			} else {
				last = byte(integer % 10)
			}
			roundUp = last%2 == 1
		}
		if roundUp {
			carry := true
			rev := pos
			for carry && rev > 0 {
				rev--
				if buf[rev] < '9' {
					buf[rev]++
					carry = false
				} else {
					buf[rev] = '0'
				}
			}
			if carry {
				if integer == math.MaxUint64 {
					intStr = "18446744073709551616"
				} else {
					intStr = strconv.FormatUint(integer+1, 10)
				}
			}
		}
	}
	endN := pos
	if st.prec >= 0 {
		endN = min(st.prec, 9)
	}
	var out strings.Builder
	out.WriteString(prefix)
	out.WriteString(intStr)
	if endN > 0 {
		out.WriteByte('.')
		out.Write(buf[:endN])
		if st.prec > 9 {
			out.WriteString(strings.Repeat("0", st.prec-9))
		}
	} else if st.prec > 0 {
		out.WriteByte('.')
		out.WriteString(strings.Repeat("0", st.prec))
	}
	out.WriteString(postfix)
	pad(sb, out.String(), st, '<')
}

func (d *DurationObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	prefix := ""
	if st.sign == '+' {
		prefix = "+"
	}
	switch {
	case d.secs > 0:
		fmtDecimal(sb, st, d.secs, d.nanos, 100_000_000, prefix, "s")
	case d.nanos >= 1_000_000:
		fmtDecimal(sb, st, uint64(d.nanos/1_000_000), d.nanos%1_000_000, 100_000, prefix, "ms")
	case d.nanos >= 1_000:
		fmtDecimal(sb, st, uint64(d.nanos/1_000), d.nanos%1_000, 100, prefix, "µs")
	default:
		fmtDecimal(sb, st, uint64(d.nanos), 0, 1, prefix, "ns")
	}
}

// InstantObj is std::time::Instant (monotonic offset from process start) and
// SystemTime (offset from the Unix epoch).
type InstantObj struct {
	d      time.Duration
	system bool
}

func (i *InstantObj) TypeName() string {
	if i.system {
		return "SystemTime"
	}
	return "Instant"
}

func (i *InstantObj) debug(in *Interp, sb *strings.Builder, st *fmtState, pos syntax.Pos) {
	sec, ns := int64(i.d/time.Second), int64(i.d%time.Second)
	if i.system {
		sb.WriteString("SystemTime { tv_sec: " + strconv.FormatInt(sec, 10) + ", tv_nsec: " + strconv.FormatInt(ns, 10) + " }")
		return
	}
	sb.WriteString("Instant { tv_sec: " + strconv.FormatInt(sec, 10) + ", tv_nsec: " + strconv.FormatInt(ns, 10) + " }")
}

func (i *InstantObj) eq(in *Interp, other Value, pos syntax.Pos) (bool, bool) {
	o, ok := peelPointers(other).R.(*InstantObj)
	if !ok {
		return false, false
	}
	return i.d == o.d, true
}

func (i *InstantObj) cmp(in *Interp, other Value, pos syntax.Pos) (int, bool) {
	o := peelPointers(other).R.(*InstantObj)
	switch {
	case i.d < o.d:
		return -1, true
	case i.d > o.d:
		return 1, true
	}
	return 0, true
}

func (i *InstantObj) hashKey(in *Interp, sb *strings.Builder) {
	sb.WriteString("inst" + strconv.FormatInt(int64(i.d), 10))
}

func (i *InstantObj) clone(in *Interp, pos syntax.Pos) Value { return nativeV(i) }

func (i *InstantObj) operator(in *Interp, op string, rhs Value, pos syntax.Pos) (Value, bool) {
	rv := peelPointers(rhs)
	switch o := rv.R.(type) {
	case *DurationObj:
		switch op {
		case "+":
			return nativeV(&InstantObj{d: i.d + o.goDur(), system: i.system}), true
		case "-":
			return nativeV(&InstantObj{d: i.d - o.goDur(), system: i.system}), true
		}
	case *InstantObj:
		if op == "-" {
			return durFromGo(i.d - o.d), true
		}
	}
	return Value{}, false
}

func (in *Interp) nowSystem() time.Duration {
	d := time.Duration(time.Now().UnixNano())
	if v, ok := scheds.Load(in.g); ok {
		d += v.(*sched).skew
	}
	return d
}

func asInstant(v Value) *InstantObj { return peelPointers(v).R.(*InstantObj) }

func initTime() {
	freeConsts["std::time::UNIX_EPOCH"] = func() Value { return nativeV(&InstantObj{system: true}) }
	assocConstTables["SystemTime"] = func() map[string]Value {
		return map[string]Value{"UNIX_EPOCH": nativeV(&InstantObj{system: true})}
	}
	assocConstTables["Duration"] = func() map[string]Value {
		return map[string]Value{
			"ZERO":        mkDuration(0, 0),
			"MAX":         mkDuration(math.MaxUint64, 999_999_999),
			"SECOND":      mkDuration(1, 0),
			"MILLISECOND": mkDuration(0, 1_000_000),
			"MICROSECOND": mkDuration(0, 1_000),
			"NANOSECOND":  mkDuration(0, 1),
		}
	}
	u64 := func(v Value) uint64 { return uint64(deref(v).Int64()) }
	assocFns("Duration", map[string]NativeFn{
		"new": func(in *Interp, args []Value, want *Ty) Value {
			secs, nanos := u64(args[0]), u64(args[1])
			return nativeV(&DurationObj{secs: secs + nanos/1e9, nanos: uint32(nanos % 1e9)})
		},
		"from_secs": func(in *Interp, args []Value, want *Ty) Value { return mkDuration(u64(args[0]), 0) },
		"from_millis": func(in *Interp, args []Value, want *Ty) Value {
			n := u64(args[0])
			return mkDuration(n/1000, uint32(n%1000)*1_000_000)
		},
		"from_micros": func(in *Interp, args []Value, want *Ty) Value {
			n := u64(args[0])
			return mkDuration(n/1_000_000, uint32(n%1_000_000)*1000)
		},
		"from_nanos": func(in *Interp, args []Value, want *Ty) Value {
			n := u64(args[0])
			return mkDuration(n/1e9, uint32(n%1e9))
		},
		"from_secs_f64": func(in *Interp, args []Value, want *Ty) Value {
			f := deref(args[0]).Float()
			if f < 0 || math.IsNaN(f) {
				in.panicf(syntax.Pos{}, "cannot convert float seconds to Duration: value is negative")
			}
			secs := math.Floor(f)
			return mkDuration(uint64(secs), uint32(math.Round((f-secs)*1e9)))
		},
		"from_secs_f32": func(in *Interp, args []Value, want *Ty) Value {
			f := deref(args[0]).Float()
			if f < 0 || math.IsNaN(f) {
				in.panicf(syntax.Pos{}, "cannot convert float seconds to Duration: value is negative")
			}
			secs := math.Floor(f)
			return mkDuration(uint64(secs), uint32(math.Round((f-secs)*1e9)))
		},
		"default": func(in *Interp, args []Value, want *Ty) Value { return mkDuration(0, 0) },
	})
	big128 := func(b *big.Int) Value { return bigV(U128, b) }
	methods("Duration", map[string]NativeMethod{
		"as_secs": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U64, recv.R.(*DurationObj).secs)
		},
		"as_millis": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return big128(new(big.Int).Quo(recv.R.(*DurationObj).totalNanos(), big.NewInt(1e6)))
		},
		"as_micros": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return big128(new(big.Int).Quo(recv.R.(*DurationObj).totalNanos(), big.NewInt(1e3)))
		},
		"as_nanos": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return big128(recv.R.(*DurationObj).totalNanos())
		},
		"as_secs_f64": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return floatV(F64, recv.R.(*DurationObj).secsF64())
		},
		"as_secs_f32": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return floatV(F32, recv.R.(*DurationObj).secsF64())
		},
		"as_millis_f64": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return floatV(F64, recv.R.(*DurationObj).secsF64()*1e3)
		},
		"subsec_millis": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U32, uint64(recv.R.(*DurationObj).nanos/1_000_000))
		},
		"subsec_micros": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U32, uint64(recv.R.(*DurationObj).nanos/1_000))
		},
		"subsec_nanos": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return uintV(U32, uint64(recv.R.(*DurationObj).nanos))
		},
		"is_zero": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := recv.R.(*DurationObj)
			return boolV(d.secs == 0 && d.nanos == 0)
		},
		"checked_add": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r, ok := recv.R.(*DurationObj).add(asDuration(args[0]))
			if !ok {
				return noneV()
			}
			return someV(nativeV(r))
		},
		"checked_sub": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r, ok := recv.R.(*DurationObj).sub(asDuration(args[0]))
			if !ok {
				return noneV()
			}
			return someV(nativeV(r))
		},
		"saturating_add": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r, ok := recv.R.(*DurationObj).add(asDuration(args[0]))
			if !ok {
				return mkDuration(math.MaxUint64, 999_999_999)
			}
			return nativeV(r)
		},
		"saturating_sub": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r, ok := recv.R.(*DurationObj).sub(asDuration(args[0]))
			if !ok {
				return mkDuration(0, 0)
			}
			return nativeV(r)
		},
		"abs_diff": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			a, b := recv.R.(*DurationObj), asDuration(args[0])
			if a.less(b) {
				a, b = b, a
			}
			r, _ := a.sub(b)
			return nativeV(r)
		},
		"checked_mul": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			r, ok := recv.R.(*DurationObj).mulInt(u64(args[0]))
			if !ok {
				return noneV()
			}
			return someV(nativeV(r))
		},
		"mul_f64": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.durFromF64(recv.R.(*DurationObj).secsF64() * deref(args[0]).Float())
		},
		"mul_f32": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.durFromF64(recv.R.(*DurationObj).secsF64() * deref(args[0]).Float())
		},
		"div_f64": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.durFromF64(recv.R.(*DurationObj).secsF64() / deref(args[0]).Float())
		},
		"div_f32": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return in.durFromF64(recv.R.(*DurationObj).secsF64() / deref(args[0]).Float())
		},
		"div_duration_f64": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return floatV(F64, recv.R.(*DurationObj).secsF64()/asDuration(args[0]).secsF64())
		},
	})

	assocFns("Instant", map[string]NativeFn{
		"now": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&InstantObj{d: in.monoNow()})
		},
	})
	assocFns("SystemTime", map[string]NativeFn{
		"now": func(in *Interp, args []Value, want *Ty) Value {
			return nativeV(&InstantObj{d: in.nowSystem(), system: true})
		},
	})
	methods("Instant", map[string]NativeMethod{
		"elapsed": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return durFromGo(in.monoNow() - recv.R.(*InstantObj).d)
		},
		"duration_since": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return durFromGo(recv.R.(*InstantObj).d - asInstant(args[0]).d)
		},
		"saturating_duration_since": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return durFromGo(recv.R.(*InstantObj).d - asInstant(args[0]).d)
		},
		"checked_duration_since": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := recv.R.(*InstantObj).d - asInstant(args[0]).d
			if d < 0 {
				return noneV()
			}
			return someV(durFromGo(d))
		},
		"checked_add": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return someV(nativeV(&InstantObj{d: recv.R.(*InstantObj).d + asDuration(args[0]).goDur()}))
		},
		"checked_sub": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return someV(nativeV(&InstantObj{d: recv.R.(*InstantObj).d - asDuration(args[0]).goDur()}))
		},
	})
	methods("SystemTime", map[string]NativeMethod{
		"elapsed": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := in.nowSystem() - recv.R.(*InstantObj).d
			if d < 0 {
				return errV2(durFromGo(-d))
			}
			return okV(durFromGo(d))
		},
		"duration_since": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			d := recv.R.(*InstantObj).d - asInstant(args[0]).d
			if d < 0 {
				return errV2(durFromGo(-d))
			}
			return okV(durFromGo(d))
		},
		"checked_add": func(in *Interp, recv *Value, args []Value, c *callCtx) Value {
			return someV(nativeV(&InstantObj{d: recv.R.(*InstantObj).d + asDuration(args[0]).goDur(), system: true}))
		},
	})
}

func (in *Interp) durFromF64(f float64) Value {
	if f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		in.panicf(syntax.Pos{}, "cannot convert float seconds to Duration: value is negative")
	}
	secs := math.Floor(f)
	return mkDuration(uint64(secs), uint32(math.Round((f-secs)*1e9)))
}

// stdIsTerminal is std::io::IsTerminal::is_terminal on a File or a stdio
// handle (or its lock).
func stdIsTerminal(in *Interp, recv *Value, args []Value, c *callCtx) Value {
	switch r := recv.R.(type) {
	case *FileObj:
		return boolV(isTerminal(r.f))
	case *StdioObj:
		switch {
		case strings.HasPrefix(r.name, "Stdin"):
			return boolV(isTerminal(os.Stdin))
		case strings.HasPrefix(r.name, "Stderr"):
			return boolV(isTerminal(os.Stderr))
		}
		return boolV(isTerminal(os.Stdout))
	}
	return boolV(false)
}
