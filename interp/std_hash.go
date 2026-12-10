package interp

import (
	"encoding/binary"
	"math/bits"

	"github.com/TechDufus/go-rust/syntax"
)

// sip13 is std's SipHasher13 (core::hash::sip), the algorithm behind
// DefaultHasher, or with 2-4 rounds the deprecated SipHasher (SipHash-2-4):
// a byte stream hasher, so any split of the same bytes across write calls
// gives the same result.
type sip13 struct {
	v0, v1, v2, v3 uint64
	tail           uint64 // unprocessed bytes, little endian
	ntail          uint   // how many bytes tail holds
	length         uint64
	cRounds        int // rounds per compressed word
	dRounds        int // finalization rounds
}

func newSip13(k0, k1 uint64) *sip13 { return newSip(k0, k1, 1, 3) }

// newSip24 is std::hash::SipHasher's SipHash-2-4.
func newSip24(k0, k1 uint64) *sip13 { return newSip(k0, k1, 2, 4) }

func newSip(k0, k1 uint64, c, d int) *sip13 {
	return &sip13{
		v0:      k0 ^ 0x736f6d6570736575,
		v1:      k1 ^ 0x646f72616e646f6d,
		v2:      k0 ^ 0x6c7967656e657261,
		v3:      k1 ^ 0x7465646279746573,
		cRounds: c,
		dRounds: d,
	}
}

func (s *sip13) round() {
	s.v0 += s.v1
	s.v1 = bits.RotateLeft64(s.v1, 13)
	s.v1 ^= s.v0
	s.v0 = bits.RotateLeft64(s.v0, 32)
	s.v2 += s.v3
	s.v3 = bits.RotateLeft64(s.v3, 16)
	s.v3 ^= s.v2
	s.v0 += s.v3
	s.v3 = bits.RotateLeft64(s.v3, 21)
	s.v3 ^= s.v0
	s.v2 += s.v1
	s.v1 = bits.RotateLeft64(s.v1, 17)
	s.v1 ^= s.v2
	s.v2 = bits.RotateLeft64(s.v2, 32)
}

func (s *sip13) compress(m uint64) {
	s.v3 ^= m
	for range s.cRounds {
		s.round()
	}
	s.v0 ^= m
}

// Write absorbs msg (io.Writer-shaped for the Hasher interface).
func (s *sip13) Write(msg []byte) (int, error) {
	n := len(msg)
	s.length += uint64(n)
	i := 0
	if s.ntail != 0 {
		for s.ntail < 8 && i < n {
			s.tail |= uint64(msg[i]) << (8 * s.ntail)
			s.ntail++
			i++
		}
		if s.ntail < 8 {
			return n, nil
		}
		s.compress(s.tail)
		s.tail, s.ntail = 0, 0
	}
	for ; i+8 <= n; i += 8 {
		s.compress(binary.LittleEndian.Uint64(msg[i:]))
	}
	for ; i < n; i++ {
		s.tail |= uint64(msg[i]) << (8 * s.ntail)
		s.ntail++
	}
	return n, nil
}

// Sum64 is Hasher::finish; it does not change the state.
func (s *sip13) Sum64() uint64 {
	t := *s
	b := (t.length&0xff)<<56 | t.tail
	t.v3 ^= b
	for range t.cRounds {
		t.round()
	}
	t.v0 ^= b
	t.v2 ^= 0xff
	for range t.dRounds {
		t.round()
	}
	return t.v0 ^ t.v1 ^ t.v2 ^ t.v3
}

// intWidth is the byte width std's Hash writes for an integer kind.
func intWidth(k IntKind) int {
	switch k {
	case I8, U8:
		return 1
	case I16, U16:
		return 2
	case I64, U64, Isize, Usize:
		return 8
	case I128, U128:
		return 16
	}
	return 4 // i32 / u32, and unsuffixed literals (i32)
}

// putInt writes the n low bytes of v (two's complement), little endian.
func (h *Hasher) putInt(v Value, n int) {
	h.put(intBytes(v, n))
}

// intBytes is the n low bytes of v (two's complement), little endian: its
// native in-memory representation.
func intBytes(v Value, n int) []byte {
	b := make([]byte, 16)
	lo := v.N
	binary.LittleEndian.PutUint64(b[:8], lo)
	if n == 16 {
		big := v.Big()
		hi := uint64(0)
		if big.Sign() < 0 {
			hi = ^uint64(0)
		}
		if w := big.Bits(); big.Sign() >= 0 && len(w) > 1 {
			hi = uint64(w[1])
		} else if big.Sign() < 0 {
			// two's complement of the magnitude over 128 bits
			var m [2]uint64
			for i, x := range big.Bits() {
				if i < 2 {
					m[i] = uint64(x)
				}
			}
			l, c := bits.Sub64(0, m[0], 0)
			hh, _ := bits.Sub64(0, m[1], c)
			lo, hi = l, hh
			binary.LittleEndian.PutUint64(b[:8], lo)
		}
		binary.LittleEndian.PutUint64(b[8:], hi)
	}
	return b[:n]
}

func (h *Hasher) putUsize(n int) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(n))
	h.put(b[:])
}

// stdHash writes v the way std's Hash impls do: integers as their native
// bytes, str with a 0xff terminator, sequences with a usize length prefix,
// tuples and derived structs field by field, derived enums with their
// discriminant first; user `impl Hash` runs with this hasher.
func (in *Interp) stdHash(h *Hasher, v Value, pos syntax.Pos) {
	v = unwrapRefs(v)
	switch v.T {
	case VUnit:
	case VBool:
		h.put([]byte{byte(v.N & 1)})
	case VChar:
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(v.N))
		h.put(b[:])
	case VInt:
		h.putInt(v, intWidth(IntKind(v.K)))
	case VStr, VString:
		h.put([]byte(v.Str()))
		h.put([]byte{0xff})
	case VTuple:
		for _, x := range v.List().E {
			in.stdHash(h, x, pos)
		}
	case VArray, VVec, VSlice:
		xs := in.elemsOf(v, pos)
		h.putUsize(len(xs))
		for _, x := range xs {
			in.stdHash(h, x, pos)
		}
	case VBox:
		in.stdHash(h, v.R.(*Box).V, pos)
	case VStruct, VEnum:
		var def *TypeDef
		if v.T == VStruct {
			def = v.Struct().Def
		} else {
			def = v.Enum().Def
		}
		if m := in.userTraitMethod(def, "Hash", "hash"); m != nil {
			cell := new(Value)
			*cell = nativeV(h)
			in.invokeMethod(m, refTo(v), []Value{refV(cell, true)}, nil, pos)
			return
		}
		if v.T == VStruct {
			for _, x := range v.Struct().F {
				in.stdHash(h, x, pos)
			}
			return
		}
		en := v.Enum()
		if len(def.Variants) > 1 {
			// derive(Hash): `discriminant_value(self)` (isize, or the
			// repr integer) before the fields.
			d := Value{T: VInt, K: uint8(Isize), N: uint64(def.Variants[en.V].Disc)}
			if rk := reprOf(def).intK; rk != IUnk {
				d.K = uint8(rk)
			}
			in.stdHash(h, d, pos)
		}
		for _, x := range en.F {
			in.stdHash(h, x, pos)
		}
	default:
		h.put([]byte(in.hashKey(v)))
	}
}
