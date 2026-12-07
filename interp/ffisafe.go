package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// FFI-safety lints (improper_ctypes for extern blocks, improper_ctypes_
// definitions for `extern "C" fn` definitions and the parameters of
// `extern "C" fn` pointer types in item signatures). They warn by default;
// reported only where `#[deny]`/`forbid` makes them errors, at the type
// written in the signature. Only verdicts certain from the written types are
// reported: generic parameters, projections and types gorust does not know
// are taken as FFI-safe.

// ffiCtx is where a type appears.
type ffiCtx uint8

const (
	ffiParam   ffiCtx = iota // a parameter or an extern static
	ffiRet                   // a return type
	ffiField                 // a field of a repr(C) type
	ffiPointee               // behind a pointer, in an extern block
)

type ffiCk struct {
	ck    *checker
	block bool // extern block (pointees are checked; Box is not FFI-safe)
	seen  map[*TypeDef]bool
	gens  *syntax.Generics // the function's generics (a `?Sized` parameter is unsized)
}

// bad reports whether t, written in module m, is certainly not FFI-safe.
func (f *ffiCk) bad(t syntax.Type, m *Module, ctx ffiCtx, depth int) bool {
	if depth > 16 {
		return false
	}
	switch t := t.(type) {
	case *syntax.ParenType:
		return f.bad(t.Elem, m, ctx, depth+1)
	case *syntax.TupleType:
		if len(t.Elems) == 0 {
			return ctx == ffiParam
		}
		return true
	case *syntax.SliceType:
		return true
	case *syntax.ArrayType:
		if ctx == ffiParam || ctx == ffiRet {
			return true // raw arrays are not passed by value
		}
		return f.bad(t.Elem, m, ffiField, depth+1)
	case *syntax.RefType:
		return f.pointer(t.Elem, m, depth)
	case *syntax.PtrType:
		return f.pointer(t.Elem, m, depth)
	case *syntax.FnPtrType:
		return rustABI(t.ABI)
	case *syntax.PathType:
		return f.path(t.Path, m, ctx, depth)
	}
	return false
}

// rustABI reports whether a fn pointer type has the Rust ABI (`fn()`).
func rustABI(abi string) bool {
	return abi == "" || abi == "Rust"
}

// pointer judges a pointer to elem: one to an unsized type is never
// FFI-safe; in an extern block the pointee is checked too.
func (f *ffiCk) pointer(elem syntax.Type, m *Module, depth int) bool {
	if f.unsized(elem, m) {
		return true
	}
	return f.block && f.bad(elem, m, ffiPointee, depth+1)
}

// unsized reports whether t certainly names an unsized type.
func (f *ffiCk) unsized(t syntax.Type, m *Module) bool {
	switch t := t.(type) {
	case *syntax.ParenType:
		return f.unsized(t.Elem, m)
	case *syntax.SliceType, *syntax.DynTraitType:
		return true
	case *syntax.PathType:
		if p := t.Path; f.gens != nil && p != nil && p.QSelf == nil && len(p.Segments) == 1 && declaredMaybeSized(f.gens, p.Segments[0].Name) {
			return true
		}
		d := f.typeDef(t.Path, m)
		return d != nil && (d == strDef || d.Name == "CStr" && (d.Mod == nil || d.Mod.Crate != f.ck.in.g.main))
	}
	return false
}

// typeDef resolves a type path to a nominal type, or nil.
func (f *ffiCk) typeDef(p *syntax.Path, m *Module) *TypeDef {
	if p == nil || p.QSelf != nil {
		return nil
	}
	if len(p.Segments) == 1 && f.ck.isGeneric(p.Segments[0].Name) {
		return nil
	}
	var ent any
	f.ck.quiet(func() { ent = f.ck.in.resolvePathIn(p, nsType, m, nil) })
	d, _ := ent.(*TypeDef)
	return d
}

func (f *ffiCk) path(p *syntax.Path, m *Module, ctx ffiCtx, depth int) bool {
	if p == nil || p.QSelf != nil || len(p.Segments) == 0 {
		return false
	}
	if len(p.Segments) == 1 && f.ck.isGeneric(p.Segments[0].Name) {
		return false
	}
	var ent any
	f.ck.quiet(func() { ent = f.ck.in.resolvePathIn(p, nsType, m, nil) })
	if a, ok := ent.(*TypeAlias); ok {
		if len(a.Generics) > 0 || a.Item == nil {
			return false
		}
		return f.bad(a.Item.Type, a.Mod, ctx, depth+1)
	}
	d, ok := ent.(*TypeDef)
	if !ok {
		return false
	}
	last := p.Segments[len(p.Segments)-1]
	var args []syntax.Type
	if last.Args != nil && !last.Args.Paren {
		for _, a := range last.Args.Args {
			if a.Type != nil {
				args = append(args, a.Type)
			}
		}
	}
	if d.Mod == nil || d.Mod.Crate != f.ck.in.g.main {
		switch {
		case d == charDef || d == strDef:
			return true
		case d == stringDef || d == vecDef:
			return true
		case d == boxDef:
			if len(args) == 1 && f.unsized(args[0], m) {
				return true
			}
			return f.block
		case d == optionDef:
			return len(args) == 1 && f.optionBad(args[0], m, depth)
		case d == resultDef:
			if len(args) == 2 {
				if tt, ok := args[1].(*syntax.TupleType); ok && len(tt.Elems) == 0 {
					return f.bad(args[0], m, ctx, depth+1)
				}
			}
		}
		switch d.Name {
		case "CString", "CStr":
			return true
		case "NonZero":
			return len(args) == 1 && f.bad(args[0], m, ctx, depth+1)
		case "PhantomData":
			return ctx != ffiField
		}
		return false
	}
	return f.user(d, ctx, depth)
}

// optionBad judges Option<a>: only the nullable pointer optimization makes
// it FFI-safe (a reference or Box to a sized type, a non-Rust fn pointer,
// NonNull, NonZero).
func (f *ffiCk) optionBad(a syntax.Type, m *Module, depth int) bool {
	switch a := a.(type) {
	case *syntax.ParenType:
		return f.optionBad(a.Elem, m, depth)
	case *syntax.RefType:
		return f.unsized(a.Elem, m) || f.block && f.bad(a.Elem, m, ffiPointee, depth+1)
	case *syntax.PtrType:
		return true
	case *syntax.FnPtrType:
		return rustABI(a.ABI)
	case *syntax.TupleType, *syntax.ArrayType, *syntax.SliceType:
		return true
	case *syntax.PathType:
		d := f.typeDef(a.Path, m)
		return d != nil && (isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef || d == stringDef || d == vecDef)
	}
	return false
}

// user judges a type of the user crate by its representation and fields.
func (f *ffiCk) user(d *TypeDef, ctx ffiCtx, depth int) bool {
	if f.seen[d] {
		return false
	}
	f.seen[d] = true
	defer delete(f.seen, d)
	switch it := d.Item.(type) {
	case *syntax.StructItem:
		if len(it.Generics.Params) > 0 {
			return false
		}
		transparent, c := reprHas(it.Attrs, "transparent"), reprHas(it.Attrs, "C")
		if !transparent && !c {
			return true
		}
		real := 0
		for _, fl := range it.Fields {
			if f.phantom(fl.Type, d.Mod) {
				continue
			}
			real++
			fc := ffiField
			if transparent {
				fc = ctx
			}
			if f.bad(fl.Type, d.Mod, fc, depth+1) {
				return true
			}
		}
		return c && real == 0 && (ctx == ffiParam || ctx == ffiRet)
	case *syntax.EnumItem:
		if len(it.Generics.Params) > 0 || reprHasAny(it.Attrs) {
			return false
		}
		for _, v := range it.Variants {
			if len(v.Fields) > 0 {
				return false
			}
		}
		return true
	}
	return false
}

// phantom reports whether t is std's PhantomData (a zero-sized field
// repr(C) and repr(transparent) types ignore).
func (f *ffiCk) phantom(t syntax.Type, m *Module) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok {
		return false
	}
	d := f.typeDef(pt.Path, m)
	return d != nil && d.Name == "PhantomData" && (d.Mod == nil || d.Mod.Crate != f.ck.in.g.main)
}

// reprHasAny reports whether attrs hold a repr with C or an integer type.
func reprHasAny(attrs []syntax.Attr) bool {
	for _, a := range attrs {
		if a.Path != "repr" {
			continue
		}
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident && (t.Text == "C" || reprHints[t.Text] && t.Text != "transparent" && t.Text != "packed" && t.Text != "simd") {
				return true
			}
		}
	}
	return false
}

// ffiSig reports the FFI-unsafe parameter and return types of a signature.
// Errors are reported at each type, or at pos when it is set (a fn pointer
// type, where rustc points).
func (ck *checker) ffiSig(params []syntax.Type, ret syntax.Type, block bool, what string, gens *syntax.Generics, pos syntax.Pos) {
	f := &ffiCk{ck: ck, block: block, seen: map[*TypeDef]bool{}, gens: gens}
	at := func(t syntax.Type) syntax.Pos {
		if pos.Line > 0 {
			return pos
		}
		return typePos(t)
	}
	for _, p := range params {
		if p != nil && f.bad(p, ck.mod, ffiParam, 0) {
			ck.errorf(at(p), "", "`extern` %s uses a type which is not FFI-safe: not FFI-safe", what)
		}
	}
	if ret != nil {
		if _, never := ret.(*syntax.NeverType); !never && f.bad(ret, ck.mod, ffiRet, 0) {
			ck.errorf(at(ret), "", "`extern` %s uses a type which is not FFI-safe: not FFI-safe", what)
		}
	}
}

// externABI reports whether a function signature declares a non-Rust ABI.
func externABI(sig *syntax.FnSig) bool {
	return sig.Extern && sig.ABI != "Rust" && !strings.HasPrefix(sig.ABI, "rust-")
}

// sigParamTypes returns the types of a signature's parameters.
func sigParamTypes(sig *syntax.FnSig) []syntax.Type {
	out := make([]syntax.Type, 0, len(sig.Params))
	for _, p := range sig.Params {
		out = append(out, p.Type)
	}
	return out
}

// ffiItem runs the FFI-safety lints over item it, at its lint levels.
func (ck *checker) ffiItem(it syntax.Item) {
	defs := ck.lintDenied("improper_ctypes_definitions")
	switch it := it.(type) {
	case *syntax.ExternBlockItem:
		if it.ABI == "Rust" || strings.HasPrefix(it.ABI, "rust-") {
			return // the Rust ABI has no FFI-safety requirement
		}
		for _, sub := range it.Items {
			attrs := itemAttrs(sub)
			if !ck.in.cfgAttrs(attrs) || !ck.lintDenied("improper_ctypes", attrs) {
				continue
			}
			switch s := sub.(type) {
			case *syntax.FnItem:
				ck.ffiSig(sigParamTypes(&s.Sig), s.Sig.Ret, true, "block", &s.Sig.Generics, syntax.Pos{})
			case *syntax.StaticItem:
				ck.ffiSig([]syntax.Type{s.Type}, nil, true, "block", nil, syntax.Pos{})
			}
		}
		return
	case *syntax.FnItem:
		if defs && externABI(&it.Sig) {
			ck.ffiSig(sigParamTypes(&it.Sig), it.Sig.Ret, false, "fn", &it.Sig.Generics, syntax.Pos{})
		}
	}
	if defs {
		ck.ffiFnPtrs(it)
	}
}

// ffiFnPtrs checks the parameters of the non-Rust fn pointer types written
// in the signature of item it (not in bodies).
func (ck *checker) ffiFnPtrs(it syntax.Item) {
	var types []syntax.Type
	switch it := it.(type) {
	case *syntax.FnItem:
		types = append(sigParamTypes(&it.Sig), it.Sig.Ret)
	case *syntax.StructItem:
		for _, fl := range it.Fields {
			types = append(types, fl.Type)
		}
	case *syntax.EnumItem:
		for _, v := range it.Variants {
			for _, fl := range v.Fields {
				types = append(types, fl.Type)
			}
		}
	case *syntax.TypeAliasItem:
		types = append(types, it.Type)
	case *syntax.StaticItem:
		types = append(types, it.Type)
	case *syntax.ConstItem:
		types = append(types, it.Type)
	}
	for _, t := range types {
		if t == nil {
			continue
		}
		visitSyntax(t, func(n any) bool {
			if fp, ok := n.(*syntax.FnPtrType); ok && !rustABI(fp.ABI) {
				ck.ffiSig(fp.Params, fp.Ret, false, "fn", nil, fp.Pos)
			}
			return true
		})
	}
}
