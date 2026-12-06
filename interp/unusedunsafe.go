package interp

import (
	"unicode"

	"github.com/TechDufus/go-rust/syntax"
)

// The unused_unsafe lint (only judged where it is denied). rustc calls an
// unsafe block used when it holds an unsafe operation of its own
// (operations inside a nested unsafe block belong to that block) or when
// unused_unsafe is allowed at it. It reports an unused block, and a used
// block nested in another used block of the same body (closures included,
// unused blocks between them passed through). An `unsafe fn` body is not
// an enclosing block, and nested items start afresh. So a block is
// reported when it is unused or any enclosing unsafe block is used.
//
// gorust proves only some unsafe operations (see unsafeOp), so the two
// halves are judged differently: "unused" syntactically, where any call,
// method call, macro, deref, field access, struct pattern or path that may
// name a static counts as a possible operation; "an enclosing block is
// used" from proven operations and allow attributes only.

// unsafeRec is an unsafe block of the body being checked.
type unsafeRec struct {
	pos    syntax.Pos // the `unsafe` keyword
	parent *unsafeRec // the enclosing unsafe block, if any
	maybe  bool       // may hold an unsafe operation of its own
	// used: the block certainly is used (it holds an operation, or
	// unused_unsafe is allowed there).
	used   bool
	denied bool // unused_unsafe is denied at the block
}

// enterUnsafe records the start of unsafe block b.
func (ck *checker) enterUnsafe(b *syntax.BlockExpr) {
	r := &unsafeRec{pos: b.UnsafePos, maybe: ck.maybeUnsafeOps(b)}
	// Inner attributes of the block may set the level: not judged.
	r.denied = len(b.Attrs) == 0 && ck.lintDenied("unused_unsafe")
	r.used = len(b.Attrs) == 0 && ck.lintAllowed("unused_unsafe")
	if n := len(ck.unsafeStack); n > 0 {
		r.parent = ck.unsafeStack[n-1]
	}
	ck.unsafeStack = append(ck.unsafeStack, r)
}

// exitUnsafe ends the innermost unsafe block. Once the outermost one ends
// (and every operation of the enclosing blocks is known), the finished
// blocks are judged.
func (ck *checker) exitUnsafe() {
	n := len(ck.unsafeStack)
	ck.unsafeDone = append(ck.unsafeDone, ck.unsafeStack[n-1])
	ck.unsafeStack = ck.unsafeStack[:n-1]
	if n > 1 {
		return
	}
	for _, r := range ck.unsafeDone {
		if !r.denied || r.pos.Line == 0 {
			continue
		}
		redundant := !r.maybe
		for p := r.parent; p != nil && !redundant; p = p.parent {
			redundant = p.used
		}
		if redundant {
			ck.deferred = append(ck.deferred, CheckError{Pos: r.pos, Msg: "unnecessary `unsafe` block"})
		}
	}
	ck.unsafeDone = ck.unsafeDone[:0]
}

// provenUnsafe marks the innermost unsafe block as holding an operation.
func (ck *checker) provenUnsafe() {
	if n := len(ck.unsafeStack); n > 0 {
		ck.unsafeStack[n-1].used = true
	}
}

// maybeUnsafeOps reports whether the statements of b, outside nested
// unsafe blocks and items, may contain an unsafe operation.
func (ck *checker) maybeUnsafeOps(b *syntax.BlockExpr) bool {
	found := false
	var visit func(n any) bool
	visit = func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.BlockExpr:
			return !x.Unsafe
		case *syntax.ItemStmt:
			return false
		case *syntax.CallExpr:
			if !ck.safeCallee(x.Fn) {
				found = true
				return false
			}
			for _, a := range x.Args {
				visitSyntax(a, visit)
			}
			return false
		case *syntax.MethodCallExpr, *syntax.MacroCall,
			*syntax.FieldExpr, *syntax.StructPat, *syntax.BuiltinExpr, *syntax.FormatArgsExpr:
			found = true
		case *syntax.UnaryExpr:
			found = x.Op == "*"
		case *syntax.PathExpr:
			found = ck.maybeStatic(x.Path)
		}
		return !found
	}
	visitSyntax(b.Stmts, visit)
	return found
}

// safeCallee reports whether callee certainly names a safe function of the
// user crate, or a tuple struct or variant constructor.
func (ck *checker) safeCallee(callee syntax.Expr) bool {
	pe, ok := callee.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil {
		return false
	}
	if len(pe.Path.Segments) == 1 && ck.hasVar(pe.Path.Segments[0].Name) {
		return false // a local: a closure or fn pointer, perhaps `unsafe fn`
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	switch d := ent.(type) {
	case *FnDef:
		return d.Item != nil && d.Mod != nil && d.Mod.Crate == ck.in.g.main && !d.Item.Sig.Unsafe && !d.Foreign
	case *VariantDef, *TypeDef:
		return true
	}
	return false
}

// maybeStatic reports whether path p may name a static (whose use may be
// unsafe): anything but a single lowercase name that is no static item.
func (ck *checker) maybeStatic(p *syntax.Path) bool {
	if p == nil || p.QSelf != nil || p.Global || len(p.Segments) != 1 {
		return true
	}
	name := p.Segments[0].Name
	for _, r := range name {
		if !unicode.IsLower(r) && r != '_' {
			return true
		}
		break
	}
	var sd *ConstDef
	ck.quiet(func() { sd = ck.staticItem(p) })
	return sd != nil
}

// stdUnsafeMethod reports a call of one of std's unsafe inherent methods
// (Vec::set_len, slice::get_unchecked, Option::unwrap_unchecked, ...) as
// an unsafe operation. Judged only for receivers of a covered std type and
// names no method of the user crate has (a user trait method could be
// picked first).
func (ck *checker) stdUnsafeMethod(e *syntax.MethodCallExpr, recv *Ty) {
	if ck.in.g.userMethods[e.Method] {
		return
	}
	rb := derefBase(recv)
	if !rb.known() {
		return
	}
	if key := stdMethodKey(rb.Def); stdUnsafeIn(key, e.Method) {
		ck.unsafeOp(startPos(e), "call to unsafe function `"+key+"::"+e.Method+"`")
	}
}

// stdUnsafeAssoc reports a call `T::f(..)` of an unsafe associated
// function or method of std type T (String::from_utf8_unchecked,
// Vec::from_raw_parts, ...) as an unsafe operation.
func (ck *checker) stdUnsafeAssoc(e *syntax.CallExpr) {
	pe, ok := e.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return
	}
	segs := pe.Path.Segments
	name := segs[len(segs)-1].Name
	if ck.in.g.userMethods[name] {
		return
	}
	prefix := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: segs[:len(segs)-1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
	d, ok := ent.(*TypeDef)
	if !ok {
		return
	}
	if key := stdMethodKey(d); stdUnsafeIn(key, name) {
		ck.unsafeOp(startPos(e), "call to unsafe function `"+key+"::"+name+"`")
	}
}

// stdUnsafeIn reports whether name is an unsafe inherent method of the std
// type of realStdUnsafeMethods key (arrays also reach slice methods).
func stdUnsafeIn(key, name string) bool {
	if key == "" {
		return false
	}
	return realStdUnsafeMethods[key][name] || key == "array" && realStdUnsafeMethods["slice"][name]
}
