package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// The unused_mut lint: a `mut` binding never mutated through its own
// mutability. A binding counts as used once a mutation whose place is
// rooted in it is checked: an assignment, a `&mut` borrow, a `ref mut`
// binding of a pattern matched against it, a method call that may take
// `&mut self`, or a call of an FnMut closure it holds. Mutations through a
// reference or raw pointer do not need the binding to be `mut`. Whenever
// the checker cannot tell (unknown types, methods it does not know, names
// used inside macros it does not see through), the binding counts as used:
// a missed mutation must never turn into a lint.

// mutRoot returns the index in ck.vars of the local whose `mut` a mutation
// of place e needs, or -1 when none does (a place behind a reference or
// pointer, or not a place of a local).
func (ck *checker) mutRoot(e syntax.Expr) int {
	for range 64 {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
		case *syntax.FieldExpr:
			if ck.placeBehindRef(x.X) {
				return -1
			}
			e = x.X
		case *syntax.IndexExpr:
			if ck.placeBehindRef(x.X) {
				return -1
			}
			e = x.X
		case *syntax.UnaryExpr:
			if x.Op != "*" {
				return -1
			}
			if t := ck.placeTyOf(x.X); t.known() && t.Def != boxDef {
				return -1 // through a reference or pointer
			}
			e = x.X
		case *syntax.PathExpr:
			return ck.varIdx(x)
		default:
			return -1
		}
	}
	return -1
}

// placeTyOf is the type of e as far as the checker knows it.
func (ck *checker) placeTyOf(e syntax.Expr) *Ty {
	if t := ck.exprTys[e]; t != nil {
		return t
	}
	if pe, ok := unparenExpr(e).(*syntax.PathExpr); ok {
		if i := ck.varIdx(pe); i >= 0 {
			return ck.vars[i].ty
		}
	}
	return nil
}

// placeBehindRef reports whether a field or element of base is certainly
// reached through a reference or raw pointer (autoderef).
func (ck *checker) placeBehindRef(base syntax.Expr) bool {
	t := ck.placeTyOf(base)
	return t.known() && (t.Def == refDef || t.Def == ptrDef)
}

// noteMutUse records that a mutation of place e uses the mutability of
// the local it is rooted in.
func (ck *checker) noteMutUse(e syntax.Expr) {
	if i := ck.mutRoot(e); i >= 0 {
		ck.vars[i].mutUsed = true
	}
}

// sharedSelfStd are std methods of strings, collections, Option and
// Result that take `&self` or `self`, never `&mut self`.
var sharedSelfStd = map[string]bool{
	"len": true, "is_empty": true, "iter": true, "clone": true, "contains": true,
	"get": true, "first": true, "last": true, "as_str": true, "as_slice": true,
	"as_bytes": true, "chars": true, "bytes": true, "lines": true, "split": true,
	"split_whitespace": true, "trim": true, "to_string": true, "to_owned": true,
	"to_vec": true, "starts_with": true, "ends_with": true, "keys": true,
	"values": true, "contains_key": true, "capacity": true, "is_some": true,
	"is_none": true, "is_ok": true, "is_err": true, "as_ref": true, "eq": true,
	"ne": true, "cmp": true, "partial_cmp": true, "join": true, "concat": true,
	"windows": true, "chunks": true, "to_uppercase": true, "to_lowercase": true,
	"unwrap": true, "expect": true, "unwrap_or": true, "into_iter": true,
	"parse": true, "char_indices": true, "binary_search": true, "repeat": true,
}

// certainlySharedSelf reports whether method name of a value of type t
// certainly takes `&self` or `self` (so calling it mutates nothing).
func (ck *checker) certainlySharedSelf(t *Ty, name string) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	switch {
	case scalarTy(t):
		return !strings.HasPrefix(name, "make_ascii")
	case d == vecDef || d == stringDef || d == strDef || d == sliceDef || d == arrayDef || d == optionDef || d == resultDef:
		return sharedSelfStd[name]
	case d.Kind == TDNative:
		switch d.Name {
		case "VecDeque", "HashMap", "HashSet", "BTreeMap", "BTreeSet", "BinaryHeap":
			return sharedSelfStd[name]
		}
		return false
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		shared := false
		for _, im := range d.Impls {
			f := im.Fns[name]
			if f == nil && im.Trait != nil {
				f = im.Trait.Fns[name]
			}
			if f == nil || f.Item == nil {
				continue
			}
			sp := f.Item.Sig.SelfParam
			if sp == nil || sp.Type != nil || sp.Ref && sp.Mut {
				return false
			}
			shared = true
		}
		return shared
	}
	return false
}

// readOnlyMacros are std macros whose expansion the checker sees and
// which do not mutate their arguments.
var readOnlyMacros = map[string]bool{
	"println": true, "print": true, "eprintln": true, "eprint": true, "format": true,
	"format_args": true, "panic": true, "assert": true, "assert_eq": true,
	"assert_ne": true, "debug_assert": true, "debug_assert_eq": true,
	"debug_assert_ne": true, "vec": true, "matches": true, "todo": true,
	"unimplemented": true, "unreachable": true, "dbg": true,
}

// macroMentions returns the names that appear in the tokens of a call in
// body of a macro other than the read-only std ones: unused_mut leaves
// those bindings alone.
func macroMentions(body *syntax.BlockExpr) map[string]bool {
	var out map[string]bool
	visitSyntax(body, func(n any) bool {
		m, ok := n.(*syntax.MacroCall)
		if !ok || m.Path == nil || len(m.Path.Segments) == 0 {
			return true
		}
		if readOnlyMacros[m.Path.Segments[len(m.Path.Segments)-1].Name] {
			return true
		}
		for _, t := range m.Tokens {
			if t.Kind == syntax.Ident {
				if out == nil {
					out = map[string]bool{}
				}
				out[t.Text] = true
			}
		}
		return true
	})
	return out
}

// unusedMut defers the unused_mut lint for the `mut` bindings among the
// locals from index mark on (their scope ends), as rustc's borrow checker
// reports it: only for bodies that type-check.
func (ck *checker) unusedMut(mark int) {
	any := false
	for i := mark; i < len(ck.vars); i++ {
		if v := &ck.vars[i]; v.mutPos.Line > 0 && !v.mutUsed {
			any = true
			break
		}
	}
	if !any || !ck.lintDenied("unused_mut") {
		return
	}
	for i := mark; i < len(ck.vars); i++ {
		v := &ck.vars[i]
		if v.mutPos.Line == 0 || v.mutUsed || strings.HasPrefix(v.name, "_") || ck.macroNames[v.name] {
			continue
		}
		ck.deferred = append(ck.deferred, CheckError{Pos: v.mutPos, Msg: "variable does not need to be mutable"})
	}
}
