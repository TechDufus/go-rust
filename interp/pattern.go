package interp

import (
	"strconv"

	"github.com/TechDufus/go-rust/syntax"
)

type bindMode uint8

const (
	bindMove bindMode = iota
	bindRef
	bindRefMut
)

// identIsBinding reports whether an identifier pattern introduces a binding
// (as opposed to naming a unit struct, unit variant or constant in scope).
func (in *Interp) identIsBinding(p *syntax.IdentPat, fr *Frame) bool {
	if p.Sub != nil || p.ByRef || p.Mut {
		return true
	}
	ent, ok := in.g.identCache[p]
	if !ok {
		ent = in.identEntity(p, fr)
		in.g.identCache[p] = ent
	}
	return ent == nil
}

func (in *Interp) identEntity(p *syntax.IdentPat, fr *Frame) any {
	e := in.lookupName(fr.mod, p.Name, nsValue)
	switch d := e.(type) {
	case *VariantDef:
		if d.Kind == syntax.UnitStruct {
			return d
		}
	case *TypeDef:
		if d.Kind == TDStruct && d.SKind == syntax.UnitStruct {
			return d
		}
	case *ConstDef:
		if !d.Static {
			return d
		}
	case *nativeConst:
		return d
	}
	if e == nil {
		if d, ok := in.lookupName(fr.mod, p.Name, nsType).(*TypeDef); ok && d.Kind == TDStruct && d.SKind == syntax.UnitStruct {
			return d
		}
	}
	return nil
}

// matchPat matches pattern p against the value stored at place, binding
// variables into fr. It reports whether the pattern matched.
func (in *Interp) matchPat(p syntax.Pat, place *Value, mode bindMode, fr *Frame) bool {
	switch p := p.(type) {
	case *syntax.WildPat, *syntax.RestPat:
		return true
	case *syntax.IdentPat:
		if !in.identIsBinding(p, fr) {
			return in.matchEntity(in.g.identCache[p], place, fr)
		}
		if p.Sub != nil && !in.matchPat(p.Sub, place, mode, fr) {
			return false
		}
		var v Value
		switch {
		case p.ByRef:
			v = refV(place, p.Mut)
		case p.Mut:
			// `mut x` binds by value, also under default binding modes:
			// the default branch below copies the referent.
			v = copyVal(*place)
		case mode == bindRef:
			v = refV(place, false)
		case mode == bindRefMut:
			v = refV(place, true)
		default:
			v = copyVal(*place)
			if in.g.anyDrop && place.T != VRef && place.T != VUnit && place.T != VInt {
				cell := fr.bind(p.Name, p.Mark, v)
				in.moves = append(in.moves, moveRec{src: place, dst: cell})
				return true
			}
		}
		fr.bind(p.Name, p.Mark, v)
		return true
	case *syntax.ParenPat:
		return in.matchPat(p.Elem, place, mode, fr)
	case *syntax.OrPat:
		mark := len(fr.vars)
		mm := len(in.moves)
		for i, alt := range p.Alts {
			if in.matchPat(alt, place, mode, fr) {
				if i > 0 && len(in.moves) > mm+1 {
					in.orderMoves(p.Alts[0], fr, mark, mm)
				}
				return true
			}
			in.moves = in.moves[:mm]
			fr.vars = fr.vars[:mark]
		}
		return false
	case *syntax.RefPat:
		v := *place
		switch v.T {
		case VRef:
			return in.matchPat(p.Elem, v.Ref(), bindMove, fr)
		case VStr, VSlice:
			// &str / &[T] values are references already.
			if sp, ok := p.Elem.(*syntax.SlicePat); ok && v.T == VSlice {
				return in.matchSeq(sp.Elems, v.List().E, bindMove, fr, &v)
			}
			return in.matchPat(p.Elem, place, bindMove, fr)
		}
		return in.matchPat(p.Elem, place, bindMove, fr)
	case *syntax.BoxPat:
		place, mode = derefForPattern(place, mode)
		if place.T == VBox {
			return in.matchPat(p.Elem, &place.R.(*Box).V, mode, fr)
		}
		return in.matchPat(p.Elem, place, mode, fr)
	case *syntax.LitPat:
		place, _ = derefForPattern(place, mode)
		return in.matchLit(p.Lit, *place, fr)
	case *syntax.RangePat:
		place, _ = derefForPattern(place, mode)
		return in.matchRange(p, *place, fr)
	case *syntax.TuplePat:
		place, mode = derefForPattern(place, mode)
		if place.T == VUnit {
			return len(p.Elems) == 0 || (len(p.Elems) == 1 && isRest(p.Elems[0]))
		}
		if place.T != VTuple {
			fail(syntax.Pos{}, "mismatched types: expected tuple, found `%s`", in.typeName(*place))
		}
		return in.matchSeq(p.Elems, place.List().E, mode, fr, nil)
	case *syntax.SlicePat:
		place, mode = derefForPattern(place, mode)
		if lr, ok := place.R.(*LazyRepeat); ok && place.T == VNative && !anyRestPat(p.Elems) {
			// `let [_, _] = a.arr`: the pattern fixes the deferred length.
			*place = arrayV(in.repeatValue(lr.elem, len(p.Elems), lr.pos))
		}
		v := *place
		if v.T == VSlice && mode == bindMove {
			// A slice value is a reference: default binding modes borrow.
			mode = bindRef
			if v.K == 1 {
				mode = bindRefMut
			}
		}
		switch v.T {
		case VArray, VVec, VSlice:
			return in.matchSeq(p.Elems, v.List().E, mode, fr, &v)
		}
		fail(syntax.Pos{}, "expected an array or slice, found `%s`", in.typeName(v))
	case *syntax.PathPat:
		ent := in.resolvePath(p.Path, nsValue, fr)
		if ent == nil {
			fail(p.Path.Pos, "cannot find unit struct, unit variant or constant `%s`", pathText(p.Path))
		}
		return in.matchEntity(ent, place, fr)
	case *syntax.TupleStructPat:
		place, mode = derefForPattern(place, mode)
		v := *place
		def, variant, _ := in.resolveStructPath(p.Path, fr)
		var fields []Value
		if variant != nil {
			if v.T != VEnum {
				fail(p.Path.Pos, "mismatched types: expected `%s`, found `%s`", def.Name, in.typeName(v))
			}
			en := v.Enum()
			if en.Def != def || en.V != variant.Idx {
				return false
			}
			fields = en.F
		} else {
			if v.T != VStruct {
				fail(p.Path.Pos, "mismatched types: expected `%s`", def.Name)
			}
			fields = v.Struct().F
		}
		return in.matchSeq(p.Elems, fields, mode, fr, nil)
	case *syntax.StructPat:
		place, mode = derefForPattern(place, mode)
		v := *place
		def, variant, sty := in.resolveStructPath(p.Path, fr)
		if sty.known() && len(sty.Args) > 0 && (v.T == VStruct || v.T == VEnum) {
			// `S4::<u8> { x, .. }` fixes the type of untyped fields.
			*place = in.coerce(v, sty)
			v = *place
		}
		var un *Struct
		var fields []Value
		var idx map[string]int
		if variant != nil {
			if v.T != VEnum {
				return false
			}
			en := v.Enum()
			if en.Def != def || en.V != variant.Idx {
				return false
			}
			fields, idx = en.F, variant.FieldIdx
		} else {
			if v.T != VStruct {
				return false
			}
			fields, idx = v.Struct().F, def.FieldIdx
			if def.Kind == TDUnion {
				un = v.Struct()
			}
		}
		for _, f := range p.Fields {
			i, ok := idx[f.Name]
			if !ok {
				fail(p.Path.Pos, "struct `%s` does not have a field named `%s`", def.Name, f.Name)
			}
			fp := &fields[i]
			if un != nil {
				fp = in.unionField(un, i)
			}
			if !in.matchPat(f.Pat, fp, mode, fr) {
				return false
			}
		}
		return true
	case *syntax.MacroPat:
		return in.matchPat(in.expandPatMacro(p.Mac, fr), place, mode, fr)
	}
	fail(syntax.Pos{}, "unsupported pattern %T", p)
	return false
}

func isRest(p syntax.Pat) bool {
	_, ok := p.(*syntax.RestPat)
	return ok
}

// derefForPattern implements default binding modes: matching a non-reference
// pattern against a reference dereferences it and switches to ref binding.
func derefForPattern(place *Value, mode bindMode) (*Value, bindMode) {
	for {
		switch place.T {
		case VRef:
			if place.K == 1 {
				if mode != bindRef {
					mode = bindRefMut
				}
			} else {
				mode = bindRef
			}
			place = place.Ref()
		case VBox:
			// Deref coercion (&Box<T> passed as &T) reaches patterns as a Box.
			place = &place.R.(*Box).V
		default:
			return place, mode
		}
	}
}

// matchSeq matches tuple/slice element patterns, handling `..` and
// `rest @ ..` bindings.
func (in *Interp) matchSeq(pats []syntax.Pat, elems []Value, mode bindMode, fr *Frame, whole *Value) bool {
	rest := -1
	for i, p := range pats {
		if isRestPat(p) {
			rest = i
			break
		}
	}
	if rest < 0 {
		if len(pats) != len(elems) {
			if whole != nil {
				return false
			}
			fail(syntax.Pos{}, "mismatched pattern arity: expected %d elements, found %d", len(elems), len(pats))
		}
		for i, p := range pats {
			if !in.matchPat(p, &elems[i], mode, fr) {
				return false
			}
		}
		return true
	}
	after := len(pats) - rest - 1
	if len(elems) < rest+after {
		return false
	}
	for i := 0; i < rest; i++ {
		if !in.matchPat(pats[i], &elems[i], mode, fr) {
			return false
		}
	}
	for i := 0; i < after; i++ {
		if !in.matchPat(pats[rest+1+i], &elems[len(elems)-after+i], mode, fr) {
			return false
		}
	}
	// rest @ .. binding
	if ip, ok := pats[rest].(*syntax.IdentPat); ok && ip.Sub != nil {
		sub := elems[rest : len(elems)-after]
		var v Value
		switch {
		case whole != nil && whole.T == VArray && mode == bindMove:
			cp := make([]Value, len(sub))
			for i, e := range sub {
				cp[i] = copyVal(e)
			}
			v = arrayV(cp)
		default:
			v = sliceV(sub, mode == bindRefMut)
		}
		if ip.ByRef {
			cell := new(Value)
			*cell = v
			v = refV(cell, ip.Mut)
		}
		fr.bind(ip.Name, ip.Mark, v)
	}
	return true
}

func isRestPat(p syntax.Pat) bool {
	switch p := p.(type) {
	case *syntax.RestPat:
		return true
	case *syntax.IdentPat:
		if p.Sub != nil {
			_, ok := p.Sub.(*syntax.RestPat)
			return ok
		}
	}
	return false
}

// matchEntity matches a unit variant, unit struct or constant.
func (in *Interp) matchEntity(ent any, place *Value, fr *Frame) bool {
	place, _ = derefForPattern(place, bindMove)
	v := *place
	switch d := ent.(type) {
	case *VariantDef:
		if v.T != VEnum {
			for v.T == VBox {
				v = v.R.(*Box).V
			}
			if v.T != VEnum {
				return false
			}
		}
		en := v.Enum()
		return en.Def == d.Def && en.V == d.Idx
	case *TypeDef:
		return v.T == VStruct && v.Struct().Def == d
	case *ConstDef:
		return in.valEq(v, in.constValue(d), syntax.Pos{})
	case *assocItem:
		cv := in.assocValue(d, fr, in.valueTy(v), syntax.Pos{})
		return in.valEq(v, cv, syntax.Pos{})
	case *nativeConst:
		return in.valEq(v, d.V, syntax.Pos{})
	}
	return false
}

func (in *Interp) patLitValue(e syntax.Expr, fr *Frame, like Value) Value {
	want := in.typeHintOf(like)
	return coerceLike(in.eval(e, fr, want), like)
}

func (in *Interp) matchLit(e syntax.Expr, v Value, fr *Frame) bool {
	if lit, ok := e.(*syntax.LitExpr); ok {
		switch lit.Kind {
		case syntax.LitStr:
			if isStrLike(v) {
				return v.Str() == lit.Val
			}
		case syntax.LitBool:
			return v.T == VBool && (v.N != 0) == lit.Bool
		case syntax.LitChar:
			if v.T == VChar {
				r := []rune(lit.Val)
				return rune(v.N) == r[0]
			}
		case syntax.LitByte:
			return v.T == VInt && v.N == uint64(lit.Val[0])
		case syntax.LitInt:
			if v.T == VInt && v.R == nil && lit.Suffix == "" {
				if n, err := strconv.ParseInt(lit.Text, 10, 64); err == nil {
					return int64(v.N) == n || (!IntKind(v.K).Signed() && v.N == uint64(n))
				}
			}
		}
	}
	return in.valEq(v, in.patLitValue(e, fr, v), syntax.Pos{})
}

func (in *Interp) matchRange(p *syntax.RangePat, v Value, fr *Frame) bool {
	if p.Lo != nil {
		lo := in.patLitValue(p.Lo, fr, v)
		if c, ok := in.valCmp(v, lo, syntax.Pos{}); !ok || c < 0 {
			return false
		}
	}
	if p.Hi != nil {
		hi := in.patLitValue(p.Hi, fr, v)
		c, ok := in.valCmp(v, hi, syntax.Pos{})
		if !ok {
			return false
		}
		if p.Inclusive {
			return c <= 0
		}
		return c < 0
	}
	return true
}

// anyRestPat reports whether a slice pattern has a `..` element.
func anyRestPat(ps []syntax.Pat) bool {
	for _, p := range ps {
		if isRestPat(p) {
			return true
		}
	}
	return false
}
