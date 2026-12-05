package interp

import (
	"reflect"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// escapingLocal returns the local whose data e borrows when e is `&x`,
// `&x.f` or `&x[i]` of an owned local of the current function (not a
// parameter), or nil.
func (ck *checker) escapingLocal(e syntax.Expr) *checkVar {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			break
		}
		e = p.X
	}
	re, ok := e.(*syntax.RefExpr)
	if !ok || re.Raw || ck.flow.closure > 0 {
		return nil
	}
	i := ck.rootVar(re.X)
	if i < 0 {
		return nil
	}
	v := &ck.vars[i]
	if v.param || !v.ty.known() || v.ty.Def == refDef || v.ty.Def == ptrDef {
		return nil
	}
	// `&x.f` where a field step derefs a reference is not local data.
	if _, bare := re.X.(*syntax.PathExpr); !bare {
		if t, _ := ck.placeMut(re.X); t == nil {
			return nil
		}
		for x := re.X; ; {
			var base syntax.Expr
			switch y := x.(type) {
			case *syntax.FieldExpr:
				base = y.X
			case *syntax.IndexExpr:
				base = y.X
			case *syntax.ParenExpr:
				base = y.X
			}
			if base == nil {
				break
			}
			if bt, _ := ck.placeMut(base); !bt.known() || bt.Def == refDef || bt.Def == boxDef || bt.Def.Kind == TDNative {
				return nil
			}
			x = base
		}
	}
	return v
}

// checkEscape reports E0515 when a function returns a reference to one of
// its own locals.
func (ck *checker) checkEscape(e syntax.Expr) {
	if r := ck.retTy; !r.known() || r.Def != refDef {
		return // e.g. a coercion to a raw pointer
	}
	if v := ck.escapingLocal(e); v != nil {
		ck.errorf(e.ExprPos(), "E0515", "cannot return reference to local variable `%s`", v.name)
	}
}

// checkStaticBorrow reports E0597 when a borrow of a local (`&x`) is given
// a `&'static` type by an annotation or a cast: the local is dropped at
// the end of its scope, long before 'static ends.
func (ck *checker) checkStaticBorrow(t syntax.Type, e syntax.Expr) {
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			break
		}
		t = p.Elem
	}
	rt, ok := t.(*syntax.RefType)
	if !ok || rt.Lifetime != "'static" {
		return
	}
	if v := ck.escapingLocal(e); v != nil && !v.shortLived {
		v.shortLived = true
		ck.errorf(e.ExprPos(), "E0597", "`%s` does not live long enough", v.name)
	}
}

// escapeRec is `r = &x;` assigning a borrow of local x to an outer local r.
type escapeRec struct {
	ref, target int
	pos         syntax.Pos
}

// noteEscape records `r = &x` when r was declared before x.
func (ck *checker) noteEscape(l, r syntax.Expr) {
	ref := ck.varIdx(l)
	v := ck.escapingLocal(r)
	if ref < 0 || v == nil {
		return
	}
	target := ck.rootVar(r.(*syntax.RefExpr).X)
	if target > ref {
		ck.flow.escapes = append(ck.flow.escapes, escapeRec{ref, target, r.ExprPos()})
	}
}

// endScope reports E0597 for borrows of locals from index mark on, about
// to go out of scope, that outer references still use afterwards.
func (ck *checker) endScope(mark int) {
	kept := ck.flow.escapes[:0]
	for _, es := range ck.flow.escapes {
		switch {
		case es.ref >= mark:
			continue // the reference dies too
		case es.target >= mark:
			name := ck.vars[es.ref].name
			for f := len(ck.flow.frames) - 1; f >= 0; f-- {
				fr := ck.flow.frames[f]
				if fr.i+1 > len(fr.stmts) {
					continue
				}
				m := mentions(fr.stmts[fr.i+1:], name)
				if m == mentionYes {
					ck.errorf(es.pos, "E0597", "`%s` does not live long enough", ck.vars[es.target].name)
				}
				if m != mentionNo {
					break
				}
			}
			continue
		}
		kept = append(kept, es)
	}
	ck.flow.escapes = kept
}

// A small, sound subset of borrow checking: a local bound to a borrow of
// another whole local (`let r = &mut x;`) conflicts with incompatible
// accesses to x made by later statements while r is still used afterwards
// (non-lexical lifetimes: a borrow lives until its last use).

// borrowRec is an active borrow `let ref = &[mut] target;`.
type borrowRec struct {
	ref, target int // indices in vars
	mut         bool
	frame       int // index in flow.frames of the block that declared ref
}

// stmtFrame is a statement list being checked and the current index.
type stmtFrame struct {
	stmts []syntax.Stmt
	i     int
}

// accessKind classifies an access to a borrowed local.
type accessKind uint8

const (
	accRead accessKind = iota
	accShared
	accMut
	accWrite
	accMove
)

// noteBorrow records `let r = &[mut] x;` just bound (r is the last local).
func (ck *checker) noteBorrow(s *syntax.LetStmt) {
	if ck.flow.cond > 0 || ck.flow.moved == nil || len(ck.flow.frames) == 0 {
		return
	}
	re, ok := s.Init.(*syntax.RefExpr)
	if !ok || re.Raw {
		return
	}
	ip, ok := s.Pat.(*syntax.IdentPat)
	if !ok || ip.ByRef || ip.Sub != nil {
		return
	}
	if _, isRef := s.Type.(*syntax.RefType); s.Type != nil && !isRef {
		return // e.g. `let p: *mut T = &mut x;` coerces to a raw pointer
	}
	ref := len(ck.vars) - 1
	if ref < 0 || ck.vars[ref].name != ip.Name {
		return
	}
	// The target is resolved in the scope before `let` bound ref (they
	// may share a name: `let x = &mut x;`).
	saved := ck.vars
	ck.vars = ck.vars[:ref]
	target := ck.varIdx(re.X)
	ck.vars = saved
	if target < 0 {
		return
	}
	ck.flow.borrows = append(ck.flow.borrows, borrowRec{ref: ref, target: target, mut: re.Mut, frame: len(ck.flow.frames) - 1})
}

// rootVar returns the local a place expression is rooted at (`x`, `x.f`,
// `x[i]`, `(x)`), or -1. Derefs end the root: `*r` accesses r's referent.
func (ck *checker) rootVar(e syntax.Expr) int {
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
		case *syntax.FieldExpr:
			e = x.X
		case *syntax.IndexExpr:
			e = x.X
		case *syntax.PathExpr:
			return ck.varIdx(x)
		default:
			return -1
		}
	}
}

// access reports a conflict between an access to local idx and a live
// borrow of it.
func (ck *checker) access(idx int, kind accessKind, pos syntax.Pos) {
	if idx < 0 {
		return
	}
	for bi := 0; bi < len(ck.flow.borrows); bi++ {
		b := ck.flow.borrows[bi]
		if b.target != idx || !b.mut && (kind == accRead || kind == accShared) {
			continue
		}
		// Closures capture precisely (patterns that inspect nothing capture
		// nothing): only their writes are certain conflicts.
		if ck.flow.closure > 0 && (kind == accRead || kind == accShared) {
			continue
		}
		if !ck.borrowLive(b) {
			continue
		}
		name := ck.vars[idx].name
		switch {
		case kind == accMut && b.mut:
			ck.errorf(pos, "E0499", "cannot borrow `%s` as mutable more than once at a time", name)
		case kind == accWrite:
			ck.errorf(pos, "E0506", "cannot assign to `%s` because it is borrowed", name)
		case kind == accMove:
			ck.errorf(pos, "E0505", "cannot move out of `%s` because it is borrowed", name)
		case kind == accMut:
			ck.errorf(pos, "E0502", "cannot borrow `%s` as mutable because it is also borrowed as immutable", name)
		default:
			ck.errorf(pos, "E0502", "cannot borrow `%s` as immutable because it is also borrowed as mutable", name)
		}
		// One report per borrow.
		ck.flow.borrows = append(ck.flow.borrows[:bi], ck.flow.borrows[bi+1:]...)
		bi--
	}
}

// borrowLive reports whether the reference of b is certainly used by a
// statement after the current one (up to the block that declared it).
func (ck *checker) borrowLive(b borrowRec) bool {
	name := ck.vars[b.ref].name
	for f := len(ck.flow.frames) - 1; f >= b.frame && f >= 0; f-- {
		fr := ck.flow.frames[f]
		if fr.i+1 > len(fr.stmts) {
			continue
		}
		switch mentions(fr.stmts[fr.i+1:], name) {
		case mentionYes:
			return true
		case mentionShadowed:
			return false
		}
	}
	return false
}

type mention uint8

const (
	mentionNo mention = iota
	mentionYes
	mentionShadowed // a new binding of the name: later uses are unclear
)

// mentions scans syntax for uses of the local name: single-segment paths,
// identifiers in unexpanded macro calls and `{name}` format captures.
func mentions(node any, name string) mention {
	res := mentionNo
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if res == mentionShadowed {
			return
		}
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() {
				return
			}
			p := v.Pointer()
			if seen[p] {
				return
			}
			seen[p] = true
			var node any
			if v.CanInterface() {
				node = v.Interface()
			}
			switch n := node.(type) {
			case *syntax.PathExpr:
				if s := n.Path.Segments; len(s) == 1 && !n.Path.Global && s[0].Name == name {
					res = mentionYes
				}
			case *syntax.IdentPat:
				if n.Name == name {
					res = mentionShadowed
					return
				}
			case *syntax.MacroCall:
				for _, t := range n.Tokens {
					if t.Kind == syntax.Ident && t.Text == name ||
						t.Kind == syntax.Str && (strings.Contains(t.Val, "{"+name+"}") || strings.Contains(t.Val, "{"+name+":")) {
						res = mentionYes
					}
				}
			}
			walk(v.Elem())
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			if v.Type() == reflect.TypeOf(syntax.Token{}) {
				return // tokens are scanned via their MacroCall
			}
			for i := 0; i < v.NumField(); i++ {
				walk(v.Field(i))
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(node))
	return res
}
