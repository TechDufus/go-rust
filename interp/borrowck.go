package interp

import (
	"reflect"
	"slices"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// escapingLocal returns the local whose data e borrows when e is `&x`,
// `&x.f` or `&x[i]` of an owned local of the current function (not a
// parameter, unless params is set), or nil.
func (ck *checker) escapingLocal(e syntax.Expr, params ...bool) *checkVar {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			break
		}
		e = p.X
	}
	re, ok := e.(*syntax.RefExpr)
	if !ok || re.Raw {
		return nil
	}
	i := ck.rootVar(re.X)
	if i < 0 {
		i = ck.ownedBoxRoot(re.X)
	}
	// Inside a closure only the closure's own locals are judged: a capture
	// may be borrowed from anywhere.
	if i < 0 || ck.flow.closure > 0 && (len(ck.closureMarks) == 0 || i < ck.closureMarks[len(ck.closureMarks)-1].mark) {
		return nil
	}
	v := &ck.vars[i]
	_, bare := unparenExpr(re.X).(*syntax.PathExpr)
	if v.param && len(params) == 0 {
		return nil
	}
	if bare && len(params) > 0 && v.ty != nil && v.ty.K == TyParam {
		return v
	}
	if !v.ty.known() || v.ty.Def == refDef || v.ty.Def == ptrDef {
		return nil
	}
	// `&x.f` where a field step derefs a reference is not local data.
	if !bare {
		if t, _ := ck.placeMut(re.X); t == nil && !ck.ownedDerefPlace(re.X) {
			return nil
		}
		for x := re.X; ; {
			var base syntax.Expr
			step := ""
			switch y := x.(type) {
			case *syntax.FieldExpr:
				base, step = y.X, "field"
			case *syntax.IndexExpr:
				base, step = y.X, "index"
			case *syntax.ParenExpr:
				base = y.X
			case *syntax.UnaryExpr:
				if y.Op == "*" {
					base, step = y.X, "deref"
				}
			}
			if base == nil {
				break
			}
			bt := ck.exprTys[base]
			if pt, _ := ck.placeMut(base); pt.known() {
				bt = pt
			}
			switch {
			case !bt.known() || bt.Def == refDef || bt.Def == ptrDef:
				return nil
			case step == "deref":
				// `&*v` of an owned Box is the local's own heap data.
				if bt.Def != boxDef {
					return nil
				}
			case step == "index" && (bt.Def == vecDef || bt.Def == stringDef):
				// `&v[..]` of an owned Vec or String borrows its own buffer.
			case step == "index" && bt.Def == boxDef && bt.arg(0).known() && bt.arg(0).Def != refDef:
				// Through an owned Box to its non-reference contents.
			case bt.Def == boxDef || bt.Def.Kind == TDNative:
				return nil
			}
			x = base
		}
	}
	return v
}

// ownedDerefPlace reports whether e is `*b` of an owned Box local or an
// index of an owned Vec or String local (places placeMut does not type).
func (ck *checker) ownedDerefPlace(e syntax.Expr) bool {
	var base syntax.Expr
	switch y := unparenExpr(e).(type) {
	case *syntax.UnaryExpr:
		if y.Op != "*" {
			return false
		}
		base = y.X
	case *syntax.IndexExpr:
		base = y.X
	default:
		return false
	}
	i := ck.varIdx(unparenExpr(base))
	if i < 0 {
		return false
	}
	t := ck.vars[i].ty
	return t.known() && (t.Def == boxDef || t.Def == vecDef || t.Def == stringDef)
}

// ownedBoxRoot returns the local a place is rooted at when the path to it
// passes through `*b` of an owned Box local (`*v`, `(*v).f`), or -1.
func (ck *checker) ownedBoxRoot(e syntax.Expr) int {
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
		case *syntax.FieldExpr:
			e = x.X
		case *syntax.IndexExpr:
			e = x.X
		case *syntax.UnaryExpr:
			if x.Op != "*" {
				return -1
			}
			i := ck.varIdx(unparenExpr(x.X))
			if i < 0 || !ck.vars[i].ty.known() || ck.vars[i].ty.Def != boxDef {
				return -1
			}
			return i
		default:
			return -1
		}
	}
}

// returnedTemp reports whether e is `&t` (or `&mut t`) of a temporary
// rustc does not promote: a non-promotable call or macro, `&mut` of an
// rvalue (literal, call, constructor; `&mut []` excepted), or a literal
// tuple, array or struct built from a local value (`&[x]`).
func (ck *checker) returnedTemp(e syntax.Expr) bool {
	re, ok := unparenExpr(e).(*syntax.RefExpr)
	if !ok || re.Raw || ck.flow.closure > 0 {
		return false
	}
	x := unparenExpr(re.X)
	if ck.unpromotable(x, 0) {
		return true
	}
	switch y := x.(type) {
	case *syntax.LitExpr, *syntax.BinaryExpr:
		return re.Mut
	case *syntax.TupleExpr:
		return len(y.Elems) > 0 && (re.Mut || ck.mentionsLocal(y))
	case *syntax.ArrayExpr:
		return len(y.Elems) > 0 && (re.Mut || ck.mentionsLocal(y))
	case *syntax.StructExpr, *syntax.CallExpr:
		return re.Mut || ck.mentionsLocal(y)
	}
	return false
}

// mentionsLocal reports whether e reads a local variable or parameter
// (outside closures), which keeps a value built from it from being
// promoted to a static.
func (ck *checker) mentionsLocal(e syntax.Expr) bool {
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		switch p := n.(type) {
		case *syntax.ClosureExpr, *syntax.MacroExpr:
			return false
		case *syntax.PathExpr:
			if pa := p.Path; pa.QSelf == nil && !pa.Global && len(pa.Segments) == 1 && ck.hasVar(pa.Segments[0].Name) {
				found = true
			}
		}
		return true
	})
	return found
}

// checkStaticBorrow reports E0597 when a borrow of a local (`&x`) is given
// a `&'static` type, or one with a lifetime parameter of an enclosing item
// (`&'a T`), by an annotation or a cast: such lifetimes outlive the body,
// and the local is dropped at the end of its scope.
func (ck *checker) checkStaticBorrow(t syntax.Type, e syntax.Expr) {
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			break
		}
		t = p.Elem
	}
	rt, ok := t.(*syntax.RefType)
	if !ok || rt.Lifetime == "" || rt.Lifetime == "'_" {
		return
	}
	if rt.Lifetime != "'static" && !slices.Contains(ck.ltScope, rt.Lifetime) {
		return
	}
	v := ck.escapingLocal(e)
	if v == nil {
		v = ck.borrowedOwnedVar(e)
	}
	if v != nil && !v.shortLived {
		v.shortLived = true
		ck.errorf(e.ExprPos(), "E0597", "`%s` does not live long enough", v.name)
		return
	}
	if x := ck.unpromotedBorrow(e); x != nil {
		ck.errorf(startPos(x), "E0716", "temporary value dropped while borrowed")
	}
}

// unpromotedBorrow returns the operand of `&x` (also as the tail of an
// `unsafe` block) when x is a value rustc does not promote to a static:
// a call of a function (const fns included) or method, or `vec![..]`,
// also inside arithmetic, tuples and arrays. Literals, constants and
// constructors of them are promoted.
func (ck *checker) unpromotedBorrow(e syntax.Expr) syntax.Expr {
	for {
		e = unparenExpr(e)
		b, ok := e.(*syntax.BlockExpr)
		if !ok || !b.Unsafe || len(b.Stmts) != 1 {
			break
		}
		es, ok := b.Stmts[0].(*syntax.ExprStmt)
		if !ok || es.Semi {
			return nil
		}
		e = es.Expr
	}
	r, ok := e.(*syntax.RefExpr)
	if !ok || r.Raw || !ck.unpromotable(r.X, 0) {
		return nil
	}
	return r.X
}

func (ck *checker) unpromotable(e syntax.Expr, depth int) bool {
	if depth > 16 {
		return false
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.MethodCallExpr:
		return true
	case *syntax.BuiltinExpr:
		return x.Name == "vec" || x.Name == "format"
	case *syntax.MacroExpr:
		if p := x.Mac.Path; p != nil && len(p.Segments) == 1 {
			n := p.Segments[0].Name
			return n == "vec" || n == "format"
		}
		return false
	case *syntax.CallExpr:
		pe, ok := x.Fn.(*syntax.PathExpr)
		if !ok {
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		switch ent.(type) {
		case nil:
			return false // unresolved: not judged
		case *VariantDef, *TypeDef:
			for _, a := range x.Args {
				if ck.unpromotable(a, depth+1) {
					return true
				}
			}
			return false
		}
		// std's #[rustc_promotable] functions (the integer types'
		// max_value / min_value, ptr::null / null_mut, RawWakerVTable::new),
		// however imported.
		segs := pe.Path.Segments
		last := segs[len(segs)-1].Name
		if last == "new" && len(segs) >= 2 && segs[len(segs)-2].Name == "RawWakerVTable" {
			var td any
			tp := &syntax.Path{Pos: pe.Path.Pos, Global: pe.Path.Global, Segments: segs[:len(segs)-1]}
			ck.quiet(func() { td = ck.in.resolvePathIn(tp, nsType, ck.mod, nil) })
			if d, ok := td.(*TypeDef); ok && d.Mod != nil && d.Mod.Crate == ck.in.g.std {
				for _, a := range x.Args {
					if ck.unpromotable(a, depth+1) {
						return true
					}
				}
				return false
			}
		}
		switch last {
		case "max_value", "min_value", "null", "null_mut":
			if fd, ok := ent.(*FnDef); !ok || fd.Mod == nil || fd.Mod.Crate != ck.in.g.main {
				return false
			}
		}
		return true // a user, const or std function
	case *syntax.BinaryExpr:
		return ck.unpromotable(x.L, depth+1) || ck.unpromotable(x.R, depth+1)
	case *syntax.UnaryExpr:
		return ck.unpromotable(x.X, depth+1)
	case *syntax.TupleExpr:
		for _, a := range x.Elems {
			if ck.unpromotable(a, depth+1) {
				return true
			}
		}
	case *syntax.ArrayExpr:
		for _, a := range x.Elems {
			if ck.unpromotable(a, depth+1) {
				return true
			}
		}
	}
	return false
}

// borrowedOwnedVar returns the variable e borrows when e is `&x` of a bare
// variable (a parameter included) whose type is a type parameter or an
// owned non-reference type: the borrow points at the variable itself, and
// no deref coercion can give it a longer lifetime.
func (ck *checker) borrowedOwnedVar(e syntax.Expr) *checkVar {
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
	if _, bare := re.X.(*syntax.PathExpr); !bare {
		return nil
	}
	i := ck.varIdx(re.X)
	if i < 0 {
		return nil
	}
	v := &ck.vars[i]
	switch {
	case v.ty == nil:
		return nil
	case v.ty.K == TyParam:
		return v
	case v.ty.known() && v.ty.Def != refDef && v.ty.Def != ptrDef && v.ty.Def != boxDef && v.ty.Def.Kind != TDNative && v.ty.Def != litIntDef && v.ty.Def != litFloatDef:
		return v
	}
	return nil
}

// escapeRec is a borrow of local target stored in the outer local ref
// (`r = &x;`, `r = Some(&x);`, `v.push(&x);`), reported at pos.
type escapeRec struct {
	ref, target  int
	pos          syntax.Pos
	viaMutMethod bool
}

// noteEscape records the borrows of locals declared after r that the
// value assigned by `r = value` stores.
func (ck *checker) noteEscape(l, r syntax.Expr) {
	ck.noteEscapeExtra(l, r)
	if ref := ck.varIdx(l); ref >= 0 {
		// A whole reassignment replaces what ref held. Unless the old value
		// is dropped by user Drop code (which still uses its borrows), the
		// earlier borrows end there.
		if !ck.dropSees(ref) {
			kept := ck.flow.escapes[:0]
			for _, es := range ck.flow.escapes {
				if es.ref != ref {
					kept = append(kept, es)
				}
			}
			ck.flow.escapes = kept
		}
		ck.noteStored(ref, r)
	}
}

// noteStored records the borrows of locals declared after the local ref
// that value stores, now held by ref.
func (ck *checker) noteStored(ref int, value syntax.Expr) {
	for _, s := range ck.storedLoans(value, nil, 0) {
		if s.target > ref {
			ck.flow.escapes = append(ck.flow.escapes, escapeRec{ref: ref, target: s.target, pos: s.pos})
		}
	}
}

// storeMethods store their arguments in a std collection receiver.
var storeMethods = map[string]bool{
	"push": true, "push_back": true, "push_front": true, "insert": true, "extend": true,
}

// noteStoreCall records `v.push(&x)`: a std collection local v storing a
// borrow of a later-declared local.
func (ck *checker) noteStoreCall(e *syntax.MethodCallExpr) {
	if !storeMethods[e.Method] || ck.flow.moved == nil {
		return
	}
	i := ck.varIdx(unparenExpr(e.Recv))
	if i < 0 {
		return
	}
	t := ck.vars[i].ty
	for t.known() && t.Def == refDef {
		t = t.arg(0)
	}
	if !t.known() || t.Def != vecDef && (t.Def.Kind != TDNative || !stdCollections[t.Def.Name]) {
		ck.noteUserStore(i, e)
		return
	}
	for _, a := range e.Args {
		before := len(ck.flow.escapes)
		ck.noteStored(i, a)
		for k := before; k < len(ck.flow.escapes); k++ {
			ck.flow.escapes[k].viaMutMethod = true
		}
	}
}

var stdCollections = map[string]bool{
	"VecDeque": true, "HashMap": true, "HashSet": true, "BTreeMap": true,
	"BTreeSet": true, "BinaryHeap": true, "LinkedList": true,
}

// storedLoan is a borrow of the local target a value stores, reported at
// pos.
type storedLoan struct {
	target int
	pos    syntax.Pos
}

// storedLoans returns the borrows of owned locals a value certainly
// stores: `&x` (also inside tuples, arrays, struct literals and
// constructor calls), reported at the `&`, and the value of a borrowing
// method chain on a local (`line.split(' ').next().unwrap()`), reported
// at the receiver.
func (ck *checker) storedLoans(e syntax.Expr, out []storedLoan, depth int) []storedLoan {
	if depth > 8 {
		return out
	}
	switch x := unparenExpr(e).(type) {
	case *syntax.PathExpr:
		// A holder (`let t = &y;`, `let a = Foo(&y);`) stores the borrows it was bound to.
		if i := ck.varIdx(x); i >= 0 {
			for _, list := range [][]borrowRec{ck.flow.borrows, ck.flow.heldLoans} {
				for _, b := range list {
					if b.ref == i && b.pos.Line > 0 {
						out = append(out, storedLoan{b.target, b.pos})
					}
				}
			}
		}
	case *syntax.RefExpr:
		if ck.escapingLocal(x) != nil {
			out = append(out, storedLoan{ck.rootVar(x.X), x.ExprPos()})
		}
	case *syntax.TupleExpr:
		for _, a := range x.Elems {
			out = ck.storedLoans(a, out, depth+1)
		}
	case *syntax.ArrayExpr:
		for _, a := range x.Elems {
			out = ck.storedLoans(a, out, depth+1)
		}
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			out = ck.storedLoans(f.Value, out, depth+1)
		}
	case *syntax.CallExpr:
		pe, ok := x.Fn.(*syntax.PathExpr)
		if !ok {
			break
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		switch ent.(type) {
		case *VariantDef, *TypeDef:
			for _, a := range x.Args {
				out = ck.storedLoans(a, out, depth+1)
			}
		}
		// std wrappers keep their argument: `Arc::new(Foo(&x))`.
		if last := pe.Path.Segments[len(pe.Path.Segments)-1].Name; last == "new" && len(x.Args) == 1 &&
			ck.stdCtor(pe.Path, make([]*Ty, 1)) != nil {
			out = ck.storedLoans(x.Args[0], out, depth+1)
		}
	case *syntax.MethodCallExpr:
		if i := ck.chainRoot(x); i >= 0 {
			out = append(out, storedLoan{i, startPos(x)})
		}
	}
	return ck.storedLoansExtra(e, out, depth)
}

// refItemMethods are borrowing std methods whose result's items (or
// Option payload) still borrow the receiver.
var refItemMethods = map[string]bool{
	"iter": true, "iter_mut": true, "lines": true, "split_whitespace": true, "split": true,
	"keys": true, "values": true, "values_mut": true, "windows": true, "chunks": true,
	"chunks_mut": true, "first": true, "last": true, "get": true, "get_mut": true,
	"first_mut": true, "last_mut": true, "front": true, "back": true,
}

// chainRoot returns the owned local whose borrow the value of a method
// chain holds: a borrowing method of a local (`s.lines()`), optionally
// followed by item-preserving adapters, an item-producing step and
// `unwrap`/`expect` when the base method's items are references. It
// returns -1 when unsure.
func (ck *checker) chainRoot(m *syntax.MethodCallExpr) int {
	itemsUsed := false
	cur := m
	for cur.Method == "unwrap" || cur.Method == "expect" {
		r, ok := unparenExpr(cur.Recv).(*syntax.MethodCallExpr)
		if !ok {
			return -1
		}
		cur, itemsUsed = r, true
	}
	if r, ok := unparenExpr(cur.Recv).(*syntax.MethodCallExpr); ok {
		switch cur.Method {
		case "next", "next_back", "nth", "last":
			cur, itemsUsed = r, true
		}
	}
	for {
		r, ok := unparenExpr(cur.Recv).(*syntax.MethodCallExpr)
		if !ok {
			break
		}
		switch cur.Method {
		case "filter", "rev", "skip", "take", "step_by", "peekable", "skip_while", "take_while":
			cur = r
			continue
		}
		return -1
	}
	if itemsUsed && !refItemMethods[cur.Method] {
		return -1
	}
	i := ck.varIdx(unparenExpr(cur.Recv))
	if i < 0 || ck.vars[i].param || ck.flow.closure > 0 {
		return -1
	}
	for _, l := range ck.methodLoans(cur, 0) {
		if l.target == i && len(l.path) == 0 {
			return i
		}
	}
	return -1
}

// endScope reports E0597 for borrows of locals from index mark on, about
// to go out of scope, that outer references still use afterwards.
func (ck *checker) endScope(mark int) {
	kept := ck.flow.escapes[:0]
	// rustc reports a dying local once, at its first borrow a destructor
	// still uses.
	dropReported := map[int]bool{}
	dropReport := func(es escapeRec) {
		if !dropReported[es.target] {
			dropReported[es.target] = true
			ck.errorf(es.pos, "E0597", "`%s` does not live long enough", ck.vars[es.target].name)
		}
	}
	for _, es := range ck.flow.escapes {
		switch {
		case es.ref >= mark:
			// Both die here, the later-declared target first: a holder
			// whose destructor sees its contents still borrows it.
			if es.ref < es.target && (ck.dropSees(es.ref) || ck.vars[es.ref].closureCapturesDrop) &&
				!(ck.vars[es.ref].guardedArm && ck.vars[es.target].guardedArm) {
				dropReport(es)
			}
			continue
		case es.target >= mark:
			if ck.dropSees(es.ref) || ck.vars[es.ref].closureCapturesDrop {
				// The outer holder's destructor uses the borrow later.
				dropReport(es)
				continue
			}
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

// borrowRec is a loan of target held by the local ref: `let ref = &[mut]
// target;`, or a reference derived from such a holder (`let z = &ref;`,
// `let w = f(ref);`). Records of one loan share its origin.
type borrowRec struct {
	ref, target int      // indices in vars
	path        []string // fields of target borrowed (nil: all of it)
	mut         bool
	frame       int // index in flow.frames of the block that declared ref
	origin      int
	// call is non-zero for a loan an argument of a call holds while the
	// call's later arguments are evaluated (ref is then -1), or that a
	// for loop's iterator holds (iter set; the loop body is frames[frame]).
	call int
	iter bool
	// pos is where the borrow of an owned local was taken, when known
	// (`let t = &y;`): storing t elsewhere stores that borrow.
	pos syntax.Pos
	// decl is set when the current statement is the `let` declaring ref:
	// its later mentions are of ref itself, not of a rebinding.
	decl bool
	// dropLive is set for an iterator temporary implementing Drop: `break`
	// does not shorten its borrow.
	dropLive bool
	// closureUnique is set for a closure's unique immutable capture through
	// an immutable `&mut` binding (E0500/E0501/E0524).
	closureUnique bool
}

// loan is a borrow of (fields of) the local target that a value holds.
type loan struct {
	target        int
	path          []string
	mut           bool
	origin        int
	closureUnique bool
}

// fruRead is the path segment of a struct update base `..x`: it reads
// the fields not written out, overlapping only loans of the whole value.
const fruRead = "\x00fru"

// readKind classifies the next read of a local (flowState.borrowRead).
type readKind uint8

const (
	borrowNone         readKind = iota // a use by value (E0503)
	borrowAlways                       // a shared borrow (E0502)
	borrowUnlessScalar                 // a borrow, but Copy scalars are used by value
)

// placePath returns the local a place expression is rooted at and its
// projection path (`s.a.b` → s, [a b]; `(*r).x` → r, [* x]), or -1.
// Built-in indexing projects (`a[i].x` → a, [[_] x]); overloaded indexing
// borrows the whole container (`s.v[i].x` → s, [v] for a Vec). A place
// reached through a reference local by auto-deref (`r.x`, `r[i]`) is
// normalized to the explicit form ([* x]).
func (ck *checker) placePath(e syntax.Expr) (int, []string) {
	var rev []string
	projected := false
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
		case *syntax.FieldExpr:
			bt := derefBase(ck.exprTys[x.X])
			if !bt.known() {
				if pt, _ := ck.placeMut(x.X); pt.known() {
					bt = derefBase(pt)
				}
			}
			if bt.known() && bt.Def.Kind == TDUnion {
				// All fields of a union occupy the same storage and alias.
				rev = append(rev[:0], unionSeg)
				projected = true
				e = x.X
				continue
			}
			if bt.known() && bt.Def.Kind == TDStruct && bt.Def.Mod != nil && bt.Def.Mod.Crate == ck.in.g.main {
				if _, own := bt.Def.FieldIdx[x.Name]; !own {
					// A field of the Deref target: `deref(&self)` borrows
					// the whole base, like an overloaded index.
					rev = rev[:0]
					projected = true
					e = x.X
					continue
				}
			}
			rev = append(rev, x.Name)
			projected = true
			e = x.X
		case *syntax.UnaryExpr:
			if x.Op != "*" {
				return -1, nil
			}
			rev = append(rev, "*")
			projected = true
			e = x.X
		case *syntax.IndexExpr:
			if bt := derefBase(ck.exprTys[x.X]); bt.known() && bt.Def != arrayDef && bt.Def != sliceDef {
				rev = rev[:0]
			} else {
				rev = append(rev, "[_]")
			}
			projected = true
			e = x.X
		case *syntax.PathExpr:
			i := ck.varIdx(x)
			if i < 0 {
				return -1, nil
			}
			var path []string
			if t := ck.vars[i].ty; projected && t.known() && t.Def == refDef && (len(rev) == 0 || rev[len(rev)-1] != "*") {
				path = append(path, "*")
			}
			for k := len(rev) - 1; k >= 0; k-- {
				path = append(path, rev[k])
			}
			return i, path
		default:
			return -1, nil
		}
	}
}

// overlaps reports whether two field paths of one local name overlapping
// places (one is a prefix of the other).
func overlaps(a, b []string) bool {
	n := min(len(a), len(b))
	for k := range n {
		if !segOverlaps(a[k], b[k]) {
			return false
		}
	}
	return true
}

// placeName renders a place as rustc's diagnostics do: fields through a
// dereference are written as fields (`r.x`), a bare dereference as `*r`,
// built-in indexing as `a[_]`.
func placeName(root string, path []string) string {
	name := root
	for k, s := range path {
		switch s {
		case fruRead, unionSeg:
		case "*":
			if k+1 < len(path) && path[k+1] != "*" && path[k+1] != fruRead {
				continue // auto-deref before a field or index
			}
			name = "*" + name
		case "[_]":
			name += s
		default:
			name += "." + s
		}
	}
	return name
}

// stmtFrame is a statement list being checked, the current index, and the
// number of locals in scope when the current statement began.
type stmtFrame struct {
	stmts   []syntax.Stmt
	i       int
	varMark int
}

// accessKind classifies an access to a borrowed local.
type accessKind uint8

const (
	accRead accessKind = iota
	accShared
	accMut
	accClosureUnique
	accWrite
	accMove
	accUpdate // compound assignment (x += v): reads, then writes
)

// noteBorrow records the loans held by the reference bound by `let r =
// init;` (r is the last local).
func (ck *checker) noteBorrow(s *syntax.LetStmt) {
	// Borrows declared inside a branch, loop body or closure are tracked
	// too: their holder is scoped to that body, and liveness only scans
	// the statements after them in it.
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 {
		return
	}
	ip, ok := s.Pat.(*syntax.IdentPat)
	if !ok || ip.ByRef || ip.Sub != nil {
		return
	}
	if isPtrType(s.Type) {
		return // e.g. `let p: *mut T = &mut x;` coerces to a raw pointer
	}
	ref := len(ck.vars) - 1
	if ref < 0 || ck.vars[ref].name != ip.Name {
		return
	}
	// The initializer is resolved in the scope before `let` bound ref
	// (they may share a name: `let x = &mut x;`).
	saved := ck.vars
	ck.vars = ck.vars[:ref]
	loans := ck.loansOf(s.Init, 0)
	stored := ck.storedLoans(s.Init, nil, 0)
	dropLive := ck.exprHasDropTemp(s.Init)
	if !dropLive {
		if b, ok := unparenExpr(s.Init).(*syntax.BlockExpr); ok && b.Async {
			_, dropLive = ck.asyncBlockLoans(b)
		}
	}
	ck.vars = saved
	frame := len(ck.flow.frames) - 1
	for _, l := range loans {
		var pos syntax.Pos
		for _, st := range stored {
			if st.target == l.target {
				pos = st.pos
			}
		}
		ck.flow.borrows = append(ck.flow.borrows, borrowRec{ref: ref, target: l.target, path: l.path, mut: l.mut, frame: frame, origin: l.origin, pos: pos, dropLive: dropLive, closureUnique: l.closureUnique})
	}
}

// loansOf returns the loans of locals a reference-valued expression
// certainly holds: `&[mut] x` borrows x (and, when x is itself a
// reference, keeps x's loans alive); a reference local holds its loans;
// a call of a user function returning `&'a T` holds the loans of the
// arguments whose parameter types mention 'a (with an elided lifetime,
// the only input reference).
func (ck *checker) loansOf(e syntax.Expr, depth int) []loan {
	if depth > 8 {
		return nil
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ck.loansOf(x.X, depth+1)
	case *syntax.RefExpr:
		if x.Raw {
			return nil
		}
		t, path := ck.placePath(x.X)
		if t < 0 {
			// A field of the reference a borrowing call returns
			// (`&c.get().f`) keeps that call's loans.
			base := x.X
			for {
				switch b := base.(type) {
				case *syntax.ParenExpr:
					base = b.X
					continue
				case *syntax.FieldExpr:
					base = b.X
					continue
				}
				break
			}
			switch base.(type) {
			case *syntax.MethodCallExpr, *syntax.CallExpr:
				return ck.loansOf(base, depth+1)
			}
			return nil
		}
		held := ck.heldLoans(t)
		if tt := ck.vars[t].ty; len(path) > 0 && (!tt.known() || tt.Def == ptrDef) {
			// Through a raw pointer or a local of unknown type: only the
			// local's own loans stay alive.
			return held
		}
		// Reborrowing through a shared reference stored behind `&mut` (e.g.
		// `lits: &mut &[T]`, `&lits[0]` / `&**lits`) or through a Copy shared
		// reference field (`&self.aux.import_map[&adapter]` where `self.aux: &Aux`)
		// copies the inner `&` pointer out and does not keep the outer place borrowed.
		if !x.Mut && len(path) >= 2 {
			if tt := ck.vars[t].ty; tt.known() && tt.Def == refDef && tt.Mut {
				if in := tt.arg(0); in.known() && in.Def == refDef && !in.Mut {
					return held
				}
			}
			if ck.pathCrossesSharedRefField(t, path) {
				return held
			}
		}
		ck.flow.origins++
		return append([]loan{{target: t, path: path, mut: x.Mut, origin: ck.flow.origins}}, held...)
	case *syntax.PathExpr:
		if i := ck.varIdx(x); i >= 0 {
			return ck.heldLoans(i)
		}
	case *syntax.CallExpr:
		if ls := ck.callLoans(x, depth); len(ls) > 0 {
			return ls
		}
		return ck.callLoansExtra(x, depth)
	case *syntax.MethodCallExpr:
		if ls := ck.methodLoans(x, depth); len(ls) > 0 {
			return ls
		}
		return ck.methodLoansExtra(x, depth)
	case *syntax.ClosureExpr:
		// A non-move closure holds loans of the locals/fields it certainly
		// captures by reference (mutable when it writes them).
		if x.Move || x.Async || x.Pos.Line == 0 {
			return nil
		}
		return ck.preciseCaptureLoans(x, len(ck.vars))
	case *syntax.TupleExpr:
		var out []loan
		for _, a := range x.Elems {
			out = append(out, ck.loansOf(a, depth+1)...)
		}
		return out
	case *syntax.ArrayExpr:
		var out []loan
		for _, a := range x.Elems {
			out = append(out, ck.loansOf(a, depth+1)...)
		}
		return out
	case *syntax.StructExpr:
		// A struct literal holds the loans of its field values, except
		// where a field declared as a raw pointer ends the borrow.
		var d *TypeDef
		var v *VariantDef
		ck.quiet(func() { d, v, _ = ck.in.resolveStructPath(x.Path, ck.frame()) })
		var fields []FieldDef
		if v != nil {
			fields = v.Fields
		} else if d != nil {
			fields = d.Fields
		} else {
			return nil
		}
		var out []loan
		for _, f := range x.Fields {
			for _, fd := range fields {
				if fd.Name == f.Name && !isPtrType(fd.Type) {
					out = append(out, ck.loansOf(f.Value, depth+1)...)
				}
			}
		}
		return out
	case *syntax.MatchExpr, *syntax.IfExpr:
		return ck.exprLoans[x]
	case *syntax.BlockExpr:
		if x.Async {
			ls, _ := ck.asyncBlockLoans(x)
			return ls
		}
		return ck.exprLoans[x]
	}
	return nil
}

// isPtrType reports whether a written type is a raw pointer.
func isPtrType(t syntax.Type) bool {
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			break
		}
		t = p.Elem
	}
	_, ok := t.(*syntax.PtrType)
	return ok
}

// ctorLoans returns the loans a tuple-struct or variant constructor call
// holds: those of its arguments, except fields declared as raw pointers.
func (ck *checker) ctorLoans(e *syntax.CallExpr, fields []FieldDef, depth int) []loan {
	var out []loan
	for i, a := range e.Args {
		if i < len(fields) && !isPtrType(fields[i].Type) {
			ls := ck.loansOf(a, depth+1)
			if len(ls) == 0 {
				if rt, ok := unparenType(fields[i].Type).(*syntax.RefType); ok {
					if vi := ck.varIdx(unparenExpr(a)); vi >= 0 && isMutRefTy(ck.vars[vi].ty) {
						ck.flow.origins++
						ls = []loan{{target: vi, path: []string{"*"}, mut: rt.Mut, origin: ck.flow.origins}}
					}
				}
			}
			out = append(out, ls...)
		}
	}
	return out
}

// stdBorrowMethods are std methods that take a receiver by reference and
// return a value borrowing it (a reference, iterator, guard, ...); true
// marks a mutable borrow.
var stdBorrowMethods = map[string]bool{
	"iter": false, "first": false, "last": false, "get": false, "as_str": false,
	"as_slice": false, "as_bytes": false, "keys": false, "values": false,
	"chars": false, "bytes": false, "lines": false, "split_whitespace": false, "split": false,
	"trim": false, "trim_start": false, "trim_end": false, "windows": false,
	"chunks": false, "front": false, "back": false, "peek": false,
	"iter_mut": true, "first_mut": true, "last_mut": true, "get_mut": true,
	"as_mut_slice": true, "values_mut": true, "front_mut": true, "back_mut": true,
	"chunks_mut": true, "peek_mut": true, "drain": true,
}

// iterAdapters are lazy iterator adapters: the iterator they return still
// holds the loans of the one they wrap.
var iterAdapters = map[string]bool{
	"enumerate": true, "rev": true, "skip": true, "take": true, "step_by": true,
	"cloned": true, "copied": true, "map": true, "filter": true, "peekable": true,
	"zip": true, "chain": true, "skip_while": true, "take_while": true,
	"filter_map": true, "flat_map": true, "inspect": true,
}

// iterLoans returns the loans the iterator of a `for` loop holds:
// `&mut v`, `v.iter()`, `s.chars()`, also through lazy adapters
// (`v.iter().enumerate()`). They live for the whole loop.
func (ck *checker) iterLoans(e syntax.Expr) []loan {
	for {
		m, ok := unparenExpr(e).(*syntax.MethodCallExpr)
		if !ok || !iterAdapters[m.Method] {
			break
		}
		e = m.Recv
	}
	return ck.loansOf(e, 0)
}

// holdLoans keeps loans live (as call-held loans) until releaseLoans is
// called with the returned id; 0 when nothing is held.
func (ck *checker) holdLoans(loans []loan) int {
	return ck.holdLoansDrop(loans, false)
}

func (ck *checker) holdLoansDrop(loans []loan, dropLive bool) int {
	if ck.flow.moved == nil || len(loans) == 0 {
		return 0
	}
	ck.flow.calls++
	id := ck.flow.calls
	for _, l := range loans {
		ck.flow.borrows = append(ck.flow.borrows, borrowRec{ref: -1, target: l.target, path: l.path, mut: l.mut, origin: l.origin, call: id, iter: true, dropLive: dropLive, frame: len(ck.flow.frames), closureUnique: l.closureUnique})
	}
	return id
}

func (ck *checker) releaseLoans(id int) {
	if id == 0 {
		return
	}
	kept := ck.flow.borrows[:0]
	for _, b := range ck.flow.borrows {
		if b.call != id {
			kept = append(kept, b)
		}
	}
	ck.flow.borrows = kept
}

// methodLoans returns the loans held by the value a method call on a local
// returns: a borrowing std method of a std collection or string, RefCell's
// borrow/borrow_mut (both take &self), or a user method taking &self /
// &mut self whose returned reference has self's lifetime.
func (ck *checker) methodLoans(e *syntax.MethodCallExpr, depth int) []loan {
	recv := e.Recv
	for {
		p, ok := recv.(*syntax.ParenExpr)
		if !ok {
			break
		}
		recv = p.X
	}
	i := ck.varIdx(recv)
	if i < 0 || !ck.vars[i].ty.known() {
		return nil
	}
	t := ck.vars[i].ty
	viaRef := t.Def == refDef
	if viaRef {
		if t = t.arg(0); !t.known() {
			return nil
		}
	}
	recvLoans := func(mut bool) []loan {
		if viaRef {
			// A reborrow `&*r` through the reference: a loan of `*r`,
			// keeping r's own loans alive.
			ck.flow.origins++
			return append([]loan{{target: i, path: []string{"*"}, mut: mut, origin: ck.flow.origins}}, ck.heldLoans(i)...)
		}
		ck.flow.origins++
		return []loan{{target: i, mut: mut, origin: ck.flow.origins}}
	}
	d := t.Def
	switch {
	case d == vecDef || d == stringDef || d == strDef || d == sliceDef || d == arrayDef:
		if mut, ok := stdBorrowMethods[e.Method]; ok {
			return recvLoans(mut)
		}
		return nil
	case d.Kind == TDNative:
		switch d.Name {
		case "HashMap", "HashSet", "BTreeMap", "BTreeSet", "VecDeque", "BinaryHeap":
			if mut, ok := stdBorrowMethods[e.Method]; ok {
				return recvLoans(mut)
			}
		case "RefCell":
			if e.Method == "borrow" || e.Method == "borrow_mut" {
				return recvLoans(false)
			}
		}
		return nil
	case d.Mod == nil || d.Mod.Crate != ck.in.g.main:
		return nil
	}
	var m *methodRef
	ck.quiet(func() { m = ck.in.staticMethodOf(d, e.Method) })
	if m == nil {
		// A method of a user Deref impl's target: autoderef borrows the
		// receiver through `deref(&self)` / `deref_mut(&mut self)`.
		if td := ck.derefTargetDef(d); td != nil {
			ck.quiet(func() { m = ck.in.staticMethodOf(td, e.Method) })
		}
	}
	if m == nil || m.fn == nil || len(m.alts) > 0 || m.fn.Item == nil {
		return nil
	}
	sig := &m.fn.Item.Sig
	sp := sig.SelfParam
	if sp == nil || !sp.Ref || sp.Type != nil {
		return nil
	}
	rt, ok := sig.Ret.(*syntax.RefType)
	if !ok {
		return nil
	}
	var out []loan
	switch rt.Lifetime {
	case "", "'_":
		return recvLoans(sp.Mut) // elision takes self's lifetime
	case "'static":
		return nil
	case sp.Lifetime:
		out = recvLoans(sp.Mut)
	}
	for _, pi := range retSources(sig) {
		if pi < len(e.Args) {
			out = append(out, ck.loansOf(e.Args[pi], depth+1)...)
		}
	}
	return out
}

// heldLoans returns the loans the local i holds.
func (ck *checker) heldLoans(i int) []loan {
	var out []loan
	for _, b := range ck.flow.borrows {
		if b.ref == i {
			out = append(out, loan{target: b.target, path: b.path, mut: b.mut, origin: b.origin, closureUnique: b.closureUnique})
		}
	}
	return out
}

// derefTargetDef returns the user type a non-generic user type d derefs to
// through its own `impl Deref`, or nil.
func (ck *checker) derefTargetDef(d *TypeDef) *TypeDef {
	if len(d.Generics) != 0 {
		return nil
	}
	for _, im := range d.Impls {
		if im.Trait == nil || im.Trait.Name != "Deref" || im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.std {
			continue
		}
		st, ok := im.Types["Target"]
		if !ok {
			return nil
		}
		var t *Ty
		ck.quiet(func() { t = ck.in.resolveTyIn(st, im.Mod, nil, nil) })
		if t.known() && t.Def.Mod != nil && t.Def.Mod.Crate == ck.in.g.main && (t.Def.Kind == TDStruct || t.Def.Kind == TDEnum) {
			return t.Def
		}
		return nil
	}
	return nil
}

// callLoans returns the loans held by the reference a call of a user
// function returns.
func (ck *checker) callLoans(e *syntax.CallExpr, depth int) []loan {
	pe, ok := e.Fn.(*syntax.PathExpr)
	if !ok || pe.Path.QSelf != nil || len(pe.Path.Segments) == 1 && !pe.Path.Global && ck.hasVar(pe.Path.Segments[0].Name) {
		return nil
	}
	if len(e.Args) == 1 && isLoanPreservingStdCtor(pe.Path) {
		return ck.loansOf(e.Args[0], depth+1)
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	switch c := ent.(type) {
	case *VariantDef:
		if c.Kind == syntax.TupleFields {
			return ck.ctorLoans(e, c.Fields, depth)
		}
		return nil
	case *TypeDef:
		if c.Kind == TDStruct && c.SKind == syntax.TupleFields {
			return ck.ctorLoans(e, c.Fields, depth)
		}
		return nil
	}
	fd, ok := ent.(*FnDef)
	if !ok || fd.Item == nil || fd.Item.Sig.SelfParam != nil {
		return nil
	}
	var out []loan
	retLt := ""
	if rt, ok := unparenType(fd.Item.Sig.Ret).(*syntax.RefType); ok {
		retLt = rt.Lifetime
	}
	for _, i := range retSources(&fd.Item.Sig) {
		if i >= len(e.Args) {
			continue
		}
		// `fn f<'a, 'b>(p: &'a mut &'b mut T) -> &'b mut T` called as
		// `f(&mut y)`: the result keeps what y borrows, not the borrow of
		// y itself, whose lifetime 'a the result does not mention.
		if pt, ok := unparenType(fd.Item.Sig.Params[i].Type).(*syntax.RefType); ok && retLt != "" && retLt != "'_" && pt.Lifetime != "" && pt.Lifetime != "'_" && pt.Lifetime != retLt {
			if re, ok := unparenExpr(e.Args[i]).(*syntax.RefExpr); ok && !re.Raw {
				out = append(out, ck.loansOf(re.X, depth+1)...)
				continue
			}
		}
		out = append(out, ck.loansOf(e.Args[i], depth+1)...)
	}
	// A function returning its own type parameter P passes on the loans
	// of the arguments declared as P: `fn to_fn_mut<F>(f: F) -> F`.
	if p := typeParamName(&fd.Item.Sig, fd.Item.Sig.Ret); p != "" {
		for i, prm := range fd.Item.Sig.Params {
			if i < len(e.Args) && typeParamName(&fd.Item.Sig, prm.Type) == p {
				out = append(out, ck.loansOf(e.Args[i], depth+1)...)
			}
		}
	}
	return out
}

// typeParamName returns the name of the type parameter of sig that t
// names exactly (no arguments, not qualified), or "".
func typeParamName(sig *syntax.FnSig, t syntax.Type) string {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return ""
	}
	name := pt.Path.Segments[0].Name
	for _, g := range sig.Generics.Params {
		if g.Kind == syntax.TypeParam && g.Name == name {
			return name
		}
	}
	return ""
}

// retSources returns the indices of the parameters whose loans a function
// returning a reference passes on, following the lifetime of the returned
// reference: a named lifetime selects the parameters mentioning it; an
// elided one the parameter holding the only input lifetime.
func retSources(sig *syntax.FnSig) []int {
	t := sig.Ret
	for {
		p, ok := t.(*syntax.ParenType)
		if !ok {
			break
		}
		t = p.Elem
	}
	rt, ok := t.(*syntax.RefType)
	if !ok {
		return nil
	}
	switch rt.Lifetime {
	case "'static":
		return nil
	case "", "'_":
		n, which := 0, -1
		for i, p := range sig.Params {
			if c := lifetimeUses(p.Type, ""); c > 0 {
				n += c
				which = i
			}
		}
		if n == 1 {
			return []int{which}
		}
		return nil
	}
	var out []int
	for i, p := range sig.Params {
		if lifetimeUses(p.Type, rt.Lifetime) > 0 {
			out = append(out, i)
		}
	}
	return out
}

// lifetimeUses counts the lifetime positions of t (references and
// lifetime arguments) that are named name, or all of them when name is
// "". Fn pointer types and Fn(..) sugar bind their own lifetimes and are
// not counted.
func lifetimeUses(t syntax.Type, name string) int {
	match := func(l string) int {
		if name == "" || l == name {
			return 1
		}
		return 0
	}
	switch t := t.(type) {
	case *syntax.RefType:
		return match(t.Lifetime) + lifetimeUses(t.Elem, name)
	case *syntax.ParenType:
		return lifetimeUses(t.Elem, name)
	case *syntax.SliceType:
		return lifetimeUses(t.Elem, name)
	case *syntax.ArrayType:
		return lifetimeUses(t.Elem, name)
	case *syntax.PtrType:
		return lifetimeUses(t.Elem, name)
	case *syntax.TupleType:
		n := 0
		for _, e := range t.Elems {
			n += lifetimeUses(e, name)
		}
		return n
	case *syntax.PathType:
		n := 0
		for _, s := range t.Path.Segments {
			if s.Args == nil || s.Args.Paren {
				continue
			}
			for _, a := range s.Args.Args {
				switch {
				case a.Lifetime != "":
					n += match(a.Lifetime)
				case a.Type != nil:
					n += lifetimeUses(a.Type, name)
				}
			}
		}
		return n
	}
	return 0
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

// access reports a conflict between an access to (the field path of)
// local idx and a live borrow of an overlapping place.
func (ck *checker) access(idx int, path []string, kind accessKind, pos syntax.Pos) {
	if idx < 0 {
		return
	}
	if kind == accWrite || kind == accUpdate || kind == accMut || kind == accClosureUnique || kind == accMove {
		// A write through a captured raw pointer does not mutate the
		// pointer itself.
		viaPtr := len(path) > 0 && path[0] == "*" && ck.vars[idx].ty.known() && ck.vars[idx].ty.Def == ptrDef
		if !viaPtr {
			ck.closureUnique(idx, kind != accMove)
		}
	}
	for bi := 0; bi < len(ck.flow.borrows); bi++ {
		b := ck.flow.borrows[bi]
		if b.target != idx || !b.mut && (kind == accRead || kind == accShared) || !overlaps(b.path, path) {
			continue
		}
		// Overwriting a reference local does not invalidate its referent:
		// loans of `*r` survive `r = ...`.
		if kind == accWrite && len(path) == 0 && len(b.path) > 0 && b.path[0] == "*" {
			if t := ck.vars[idx].ty; t.known() && t.Def == refDef {
				continue
			}
		}
		// Closures capture precisely (patterns that inspect nothing capture
		// nothing): only their writes are certain conflicts.
		if ck.flow.closure > 0 && (kind == accRead || kind == accShared) {
			continue
		}
		if !ck.borrowLive(b) {
			continue
		}
		name := placeName(ck.vars[idx].name, path)
		switch {
		case kind == accClosureUnique && b.closureUnique:
			ck.errorf(pos, "E0524", "two closures require unique access to `%s` at the same time", name)
		case kind == accClosureUnique:
			ck.errorf(pos, "E0500", "closure requires unique access to `%s` but it is already borrowed", name)
		case kind == accMut && b.closureUnique:
			ck.errorf(pos, "E0501", "cannot borrow `%s` as mutable because previous closure requires unique access", name)
		case (kind == accShared || kind == accRead) && b.closureUnique:
			ck.errorf(pos, "E0501", "cannot borrow `%s` as immutable because previous closure requires unique access", name)
		case kind == accMut && b.mut:
			ck.errorf(pos, "E0499", "cannot borrow `%s` as mutable more than once at a time", name)
		case kind == accUpdate && b.mut:
			ck.errorf(pos, "E0503", "cannot use `%s` because it was mutably borrowed", name)
		case kind == accWrite || kind == accUpdate:
			ck.errorf(pos, "E0506", "cannot assign to `%s` because it is borrowed", name)
		case kind == accMove:
			ck.errorf(pos, "E0505", "cannot move out of `%s` because it is borrowed", name)
		case kind == accMut:
			ck.errorf(pos, "E0502", "cannot borrow `%s` as mutable because it is also borrowed as immutable", name)
		case kind == accRead:
			ck.errorf(pos, "E0503", "cannot use `%s` because it was mutably borrowed", name)
		default:
			ck.errorf(pos, "E0502", "cannot borrow `%s` as immutable because it is also borrowed as mutable", name)
		}
		// One report per access, and per loan (all its holders).
		kept := ck.flow.borrows[:0]
		for _, o := range ck.flow.borrows {
			if o.origin != b.origin {
				kept = append(kept, o)
			}
		}
		ck.flow.borrows = kept
		return
	}
}

// callArgs evaluates the arguments of a call with eval, keeping the loans
// each argument holds (`&x`, `&mut *a`, a reference local, ...) live while
// the later arguments are evaluated: `f(&*a, g(&mut a))` and `f(&*a, a)`
// conflict, as in rustc (plain arguments are not two-phase borrows).
func (ck *checker) callArgs(args []syntax.Expr, evalArg func(int, syntax.Expr)) {
	eval := func(i int, a syntax.Expr) {
		ck.markValueBlock(a)
		ck.argDepth++
		evalArg(i, a)
		ck.argDepth--
		ck.unsizedArg(a)
	}
	if ck.flow.moved == nil || len(args) < 2 {
		for i, a := range args {
			eval(i, a)
		}
		return
	}
	ck.flow.calls++
	id := ck.flow.calls
	for i, a := range args {
		eval(i, a)
		if i == len(args)-1 {
			break
		}
		ck.commitMoves()
		for _, l := range ck.loansOf(a, 0) {
			ck.flow.borrows = append(ck.flow.borrows, borrowRec{ref: -1, target: l.target, path: l.path, mut: l.mut, origin: l.origin, call: id})
		}
	}
	kept := ck.flow.borrows[:0]
	for _, b := range ck.flow.borrows {
		if b.call != id {
			kept = append(kept, b)
		}
	}
	ck.flow.borrows = kept
}

// unsizedArg reports E0277 for a call argument `*x` whose value is
// dynamically sized: arguments are passed by value and must be Sized.
func (ck *checker) unsizedArg(a syntax.Expr) {
	if ck.unsizedValue(a) {
		ck.errorf(startPos(a), "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(ck.exprTys[a]))
	}
}

// unsizedValue reports whether e is `*x` with a dynamically sized value.
func (ck *checker) unsizedValue(e syntax.Expr) bool {
	u, ok := unparenExpr(e).(*syntax.UnaryExpr)
	return ok && u.Op == "*" && ck.dynSized(ck.exprTys[e], 0)
}

// dynSized reports whether t is certainly dynamically sized: `str`, `[T]`,
// `dyn Trait`, or a user struct whose last field is.
func (ck *checker) dynSized(t *Ty, depth int) bool {
	switch {
	case t == nil || depth > 8:
		return false
	case t.K == TyDyn:
		return true
	case !t.known():
		return false
	case t.Def == strDef || t.Def == sliceDef:
		return true
	}
	d := t.Def
	if d.Kind != TDStruct || d.Mod == nil || d.Mod.Crate != ck.in.g.main || len(d.Fields) == 0 {
		return false
	}
	return ck.dynSized(ck.fieldTy(d, &d.Fields[len(d.Fields)-1], t.Args), depth+1)
}

// borrowLive reports whether the reference of b is certainly used by a
// statement after the current one (up to the block that declared it).
func (ck *checker) borrowLive(b borrowRec) bool {
	if b.iter {
		if ck.flow.inReturnExpr != nil && !b.dropLive {
			return false
		}
		return ck.iterLoanLive(b)
	}
	if b.call != 0 {
		return true
	}
	if b.dropLive {
		if b.ref < 0 || b.ref >= len(ck.vars) {
			return true
		}
		if _, moved := ck.flow.moved[b.ref]; !moved {
			return true
		}
	}
	if ck.dropHolder(b.ref) {
		return true // the holder's Drop impl uses it at the end of its scope
	}
	name := ck.vars[b.ref].name
	if ck.flow.inReturnExpr != nil {
		return mentions(ck.flow.inReturnExpr, name) == mentionYes
	}
	shadowIdx := -1
	for j := b.ref + 1; j < len(ck.vars); j++ {
		if ck.vars[j].name == name {
			shadowIdx = j
			break
		}
	}
	if shadowIdx < 0 && len(ck.flow.currentArgs) > 0 && (b.mut || ck.flow.currentArgsAll) && methodArgsMentionVar(ck.flow.currentArgs, name) {
		return true
	}
	if n := len(ck.flow.frames); n > 0 {
		// A `let` rebinding or plain `name = rhs` (not reading `name`) in the
		// current statement ends the old borrow before `rhs` / later statements.
		fr := ck.flow.frames[n-1]
		if fr.i < len(fr.stmts) && !b.decl {
			if ls, ok := fr.stmts[fr.i].(*syntax.LetStmt); ok && patBinds(ls.Pat, name) {
				return false
			}
			if b.origin > 0 {
				if es, ok := fr.stmts[fr.i].(*syntax.ExprStmt); ok {
					if a, ok := unparenExpr(es.Expr).(*syntax.AssignExpr); ok && a.Op == "=" {
						if p, ok := unparenExpr(a.L).(*syntax.PathExpr); ok && p.Path.QSelf == nil && !p.Path.Global && len(p.Path.Segments) == 1 && p.Path.Segments[0].Name == name {
							if mentions(a.R, name) != mentionYes {
								return false
							}
						}
					}
				}
			}
		}
	}
	for f := len(ck.flow.frames) - 1; f >= b.frame && f >= 0; f-- {
		fr := ck.flow.frames[f]
		// If the current statement itself is a `return` / `break` / `continue`,
		// execution will not reach later statements in this frame or outer frames.
		if fr.i < len(fr.stmts) && stmtUncondDiverges(fr.stmts[fr.i]) {
			return false
		}
		if fr.i+1 > len(fr.stmts) {
			continue
		}
		// If a later binding with the same name was already in scope when this
		// frame's current statement started (e.g. a match arm or inner `let`
		// shadowing `name`), any mention of `name` in the rest of this frame
		// refers to that inner binding, not `b.ref`.
		if shadowIdx >= 0 && shadowIdx < fr.varMark {
			if stmtsUncondDiverge(fr.stmts[fr.i+1:]) {
				return false
			}
			continue
		}
		switch mentionsStmts(fr.stmts[fr.i+1:], name) {
		case mentionYes:
			return true
		case mentionShadowed:
			return false
		}
		if stmtsUncondDiverge(fr.stmts[fr.i+1:]) {
			return false
		}
	}
	return false
}

// mentionsStmts is mentions over a statement list, where a top-level
// `name = value;` not reading name ends the old value (like a shadowing
// binding: later mentions are of the new value).
func mentionsStmts(stmts []syntax.Stmt, name string) mention {
	for _, s := range stmts {
		if es, ok := s.(*syntax.ExprStmt); ok {
			if a, ok := unparenExpr(es.Expr).(*syntax.AssignExpr); ok && a.Op == "=" {
				if p, ok := a.L.(*syntax.PathExpr); ok && p.Path.QSelf == nil && !p.Path.Global && len(p.Path.Segments) == 1 && p.Path.Segments[0].Name == name {
					if mentions(a.R, name) == mentionYes {
						return mentionYes
					}
					return mentionShadowed
				}
			}
		}
		if m := mentions(s, name); m != mentionNo {
			return m
		}
	}
	return mentionNo
}

// patBinds reports whether pattern p binds name.
func patBinds(p syntax.Pat, name string) bool {
	found := false
	visitSyntax(p, func(n any) bool {
		if ip, ok := n.(*syntax.IdentPat); ok && ip.Name == name {
			found = true
		}
		return !found
	})
	return found
}

// noteRefBindings records the loans `ref`/`ref mut` bindings of pattern p
// (bound from index mark on) hold of the matched place scrut, an owned
// local or a field path of one: `match x { Some(ref r) => .. }`.
func (ck *checker) noteRefBindings(p syntax.Pat, scrut syntax.Expr, mark int) {
	if ck.flow.moved == nil || len(ck.flow.frames) == 0 || scrut == nil {
		return
	}
	target, path := ck.placePath(unparenExpr(scrut))
	if target < 0 || target >= mark {
		return
	}
	if t := ck.vars[target].ty; !t.known() || t.Def == refDef || t.Def == ptrDef || t.Def == boxDef || t.Def.Kind == TDNative {
		return
	}
	if len(path) == 0 && ck.partsPat(p, ck.vars[target].ty, 0) {
		ck.refParts(target, p, mark) // tuple and struct parts, precisely
		return
	}
	frame := len(ck.flow.frames) - 1
	var walk func(p syntax.Pat, path []string)
	walk = func(p syntax.Pat, path []string) {
		switch q := p.(type) {
		case *syntax.ParenPat:
			walk(q.Elem, path)
		case *syntax.OrPat:
			for _, a := range q.Alts {
				walk(a, path)
			}
		case *syntax.IdentPat:
			if q.ByRef {
				for i := len(ck.vars) - 1; i >= mark; i-- {
					if ck.vars[i].name == q.Name {
						ck.flow.origins++
						ck.flow.borrows = append(ck.flow.borrows, borrowRec{ref: i, target: target, path: path, mut: q.Mut, frame: frame, origin: ck.flow.origins})
						break
					}
				}
			}
			if q.Sub != nil {
				walk(q.Sub, path)
			}
		case *syntax.TupleStructPat:
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(q.Path, nsValue, ck.mod, nil) })
			if _, ok := ent.(*VariantDef); ok {
				for _, e := range q.Elems {
					walk(e, path) // a variant's payload: the enum place itself
				}
			}
		case *syntax.StructPat:
			var v *VariantDef
			ck.quiet(func() { _, v, _ = ck.in.resolveStructPath(q.Path, ck.frame()) })
			if v != nil {
				for _, f := range q.Fields {
					walk(f.Pat, path)
				}
			}
		}
		// Fields of tuples and structs, slice elements, references, boxes
		// and macros: parts of the place whose later reads gorust tracks
		// only as a whole; not judged.
	}
	walk(p, path)
}

// dropHolder reports whether the local i, still unmoved, has a user type
// implementing Drop, or a user struct with such a field (drop glue): its
// value is used when its scope ends.
func (ck *checker) dropHolder(i int) bool {
	if i < 0 || i >= len(ck.vars) {
		return false
	}
	if _, moved := ck.flow.moved[i]; moved {
		return false
	}
	return ck.userDropGlue(ck.vars[i].ty, 0) || ck.userDropGlueExtra(ck.vars[i].ty, 0)
}

// userDropGlue reports whether t is a user type implementing Drop, or a
// user struct one of whose fields (recursively) is.
func (ck *checker) userDropGlue(t *Ty, depth int) bool {
	if !t.known() || depth > 8 || t.Def.Mod == nil || t.Def.Mod.Crate != ck.in.g.main {
		return false
	}
	d := t.Def
	if ck.implementsDrop(d) {
		return true
	}
	if d.Kind != TDStruct {
		return false
	}
	for k := range d.Fields {
		if ck.userDropGlue(ck.fieldTy(d, &d.Fields[k], t.Args), depth+1) {
			return true
		}
	}
	return false
}

// iterLoanLive reports whether a for loop's iterator, holding loan b, may
// be used after the current statement: unless a `break` or `return`
// follows at the top level of the current block or an enclosing one inside
// the loop body, the next iteration uses it (NLL: `v.push(2); break;` in
// the body is fine). A `continue` keeps it live.
func (ck *checker) iterLoanLive(b borrowRec) bool {
	if b.dropLive {
		return true
	}
	for f := len(ck.flow.frames) - 1; f >= b.frame && f >= 0; f-- {
		fr := ck.flow.frames[f]
		if fr.i+1 > len(fr.stmts) {
			continue
		}
		for _, s := range fr.stmts[fr.i+1:] {
			es, ok := s.(*syntax.ExprStmt)
			if !ok {
				continue
			}
			switch unparenExpr(es.Expr).(type) {
			case *syntax.BreakExpr, *syntax.ReturnExpr:
				return false
			case *syntax.ContinueExpr:
				return true
			}
		}
	}
	return true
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
				for ti, t := range n.Tokens {
					if t.Kind == syntax.Ident && t.Text == name && (ti == 0 || n.Tokens[ti-1].Text != ".") ||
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

// forcedOuterRefs maps the type parameters among names whose explicit
// argument in ga is a reference with 'static or an enclosing item's
// lifetime (`::<&'static u32>`).
func (ck *checker) forcedOuterRefs(names []string, ga *syntax.GenericArgs) map[string]bool {
	if ga == nil || ga.Paren {
		return nil
	}
	var out map[string]bool
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
			continue
		}
		if k >= len(names) {
			break
		}
		if rt, ok := a.Type.(*syntax.RefType); ok && (rt.Lifetime == "'static" || rt.Lifetime != "" && rt.Lifetime != "'_" && slices.Contains(ck.ltScope, rt.Lifetime)) {
			if out == nil {
				out = map[string]bool{}
			}
			out[names[k]] = true
		}
		k++
	}
	return out
}

// forcedBorrow reports E0597 when value, passed where the declared type is
// a type parameter forced to an outer-lifetime reference or a `&'static`
// reference (a struct field `x: &'static u32`), borrows a local.
func (ck *checker) forcedBorrow(forced map[string]bool, declared syntax.Type, value syntax.Expr) {
	if rt, ok := declared.(*syntax.RefType); ok {
		if rt.Lifetime != "'static" {
			return
		}
	} else if pt, ok := declared.(*syntax.PathType); !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.QSelf != nil || !forced[pt.Path.Segments[0].Name] {
		return
	}
	v := ck.outlivedLocal(value)
	if v == nil {
		v = ck.borrowedOwnedVar(value)
	}
	if v != nil {
		ck.errorf(ck.outlivedPos(value), "E0597", "`%s` does not live long enough", v.name)
		return
	}
	ck.checkVarBorrowForOuter(value)
}

// typeParamNames lists the type parameters of g in order.
func typeParamNames(g *syntax.Generics) []string {
	var out []string
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			out = append(out, p.Name)
		}
	}
	return out
}

// forcedFields checks the field values of a tuple constructor of a type
// with the given type parameters instantiated by ga.
func (ck *checker) forcedFields(generics []string, ga *syntax.GenericArgs, fields []FieldDef, values []syntax.Expr) {
	forced := ck.forcedOuterRefs(generics, ga)
	for i := range fields {
		if i < len(values) {
			ck.forcedBorrow(forced, fields[i].Type, values[i])
		}
	}
}

// forcedCall checks the arguments of a call of ent (resolved from path p)
// against parameters or tuple fields of a type parameter forced to an
// outer-lifetime reference by p's generic arguments (E0597).
func (ck *checker) forcedCall(ent any, p *syntax.Path, e *syntax.CallExpr) {
	if len(p.Segments) == 0 {
		return
	}
	ga := p.Segments[len(p.Segments)-1].Args
	switch d := ent.(type) {
	case *FnDef:
		if d.Item == nil || d.Item.Sig.SelfParam != nil {
			return
		}
		if forced := ck.forcedOuterRefs(typeParamNames(&d.Item.Sig.Generics), ga); forced != nil {
			for i, prm := range d.Item.Sig.Params {
				if i < len(e.Args) {
					ck.forcedBorrow(forced, prm.Type, e.Args[i])
				}
			}
		}
	case *VariantDef:
		if d.Kind != syntax.TupleFields {
			return
		}
		if ga == nil && len(p.Segments) >= 2 {
			ga = p.Segments[len(p.Segments)-2].Args // SomeEnum::<T>::Variant
		}
		ck.forcedFields(d.Def.Generics, ga, d.Fields, e.Args)
	case *TypeDef:
		if d.Kind == TDStruct && d.SKind == syntax.TupleFields {
			ck.forcedFields(d.Generics, ga, d.Fields, e.Args)
		}
	}
}

// selfCtorForced checks `Self(..)` in an impl of a tuple struct written with
// reference arguments (`impl A<&'static u8>`, `impl<'a> A<&'a u8>`,
// `impl A<&u8>`): every such lifetime outlives the method body, so a field
// of that parameter's type cannot hold a borrow of a local (E0597).
func (ck *checker) selfCtorForced(e *syntax.CallExpr) {
	pt, ok := ck.implSelf.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return
	}
	var t *Ty
	ck.quiet(func() { t = ck.resolve(ck.implSelf) })
	if !t.known() || t.Def.Kind != TDStruct || t.Def.SKind != syntax.TupleFields {
		return
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || ga.Paren {
		return
	}
	names := t.Def.Generics
	var forced map[string]bool
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" || a.Type == nil {
			continue
		}
		if k >= len(names) {
			break
		}
		if _, ok := a.Type.(*syntax.RefType); ok {
			if forced == nil {
				forced = map[string]bool{}
			}
			forced[names[k]] = true
		}
		k++
	}
	if forced == nil {
		return
	}
	for i, f := range t.Def.Fields {
		if i < len(e.Args) {
			ck.forcedBorrow(forced, f.Type, e.Args[i])
		}
	}
}

// outlivedLocal is escapingLocal for a borrow that must outlive the whole
// function ('static or a lifetime parameter of an enclosing item): inside a
// closure, the enclosing function's locals fail it too.
func (ck *checker) outlivedLocal(e syntax.Expr) *checkVar {
	saved := ck.flow.closure
	ck.flow.closure = 0
	defer func() { ck.flow.closure = saved }()
	return ck.escapingLocal(e)
}

// qselfForced checks a trait method called through a qualified path
// (`<&'a u32 as Tr<_>>::method(&a, ..)`): a by-value self whose written type
// is a reference with 'static or an enclosing item's lifetime, or a method
// type parameter forced by a turbofish, cannot borrow a local (E0597).
func (ck *checker) qselfForced(p *syntax.Path, e *syntax.CallExpr) {
	if p.QTrait == nil || len(p.Segments) == 0 || len(e.Args) == 0 {
		return
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(p.QTrait, nsType, ck.mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
		return
	}
	last := p.Segments[len(p.Segments)-1]
	fd := tr.Fns[last.Name]
	if fd == nil || fd.Item.Sig.SelfParam == nil {
		return
	}
	sp := fd.Item.Sig.SelfParam
	if rt, ok := p.QSelf.(*syntax.RefType); ok && !sp.Ref && sp.Type == nil &&
		(rt.Lifetime == "'static" || rt.Lifetime != "" && rt.Lifetime != "'_" && slices.Contains(ck.ltScope, rt.Lifetime)) {
		if v := ck.outlivedLocal(e.Args[0]); v != nil {
			ck.errorf(ck.outlivedPos(e.Args[0]), "E0597", "`%s` does not live long enough", v.name)
		}
	}
	forced := ck.forcedOuterRefs(typeParamNames(&fd.Item.Sig.Generics), last.Args)
	if q := p.QTrait.Segments; len(q) > 0 {
		for k, b := range ck.forcedOuterRefs(tr.Params, q[len(q)-1].Args) {
			if forced == nil {
				forced = map[string]bool{}
			}
			forced[k] = b
		}
	}
	if forced != nil {
		for i, prm := range fd.Item.Sig.Params {
			if i+1 < len(e.Args) {
				ck.forcedBorrow(forced, prm.Type, e.Args[i+1])
			}
		}
	}
}

// outlivedPos is where rustc reports an outlivedLocal borrow e: at the `&`,
// or, for a capture inside a closure, at the captured place.
func (ck *checker) outlivedPos(e syntax.Expr) syntax.Pos {
	if re, ok := unparenExpr(e).(*syntax.RefExpr); ok && ck.flow.closure > 0 && len(ck.closureMarks) > 0 {
		if i := ck.rootVar(re.X); i >= 0 && i < ck.closureMarks[len(ck.closureMarks)-1].mark {
			return startPos(re.X)
		}
	}
	return startPos(e)
}

// turboForced checks a method call whose turbofish forces a method type
// parameter to an outer-lifetime reference (`a.method::<&'static u32>(b,
// &c)`): an argument declared with that parameter cannot borrow a local
// (E0597). The method is judged only when the user crate declares exactly
// one method of that name.
func (ck *checker) turboForced(e *syntax.MethodCallExpr) {
	if e.Turbo == nil || !ck.in.g.userMethods[e.Method] {
		return
	}
	var fd *FnDef
	n := 0
	note := func(f *FnDef) {
		if f != nil && f != fd {
			fd = f
			n++
		}
	}
	seenTrait := map[*TraitDef]bool{}
	for _, ims := range [][]*Impl{ck.in.g.userImpls, ck.in.g.blanketImpls} {
		for _, im := range ims {
			note(im.Fns[e.Method])
			if im.Trait != nil && !seenTrait[im.Trait] {
				seenTrait[im.Trait] = true
				if f := im.Trait.Fns[e.Method]; f != nil && f.Item.Body != nil && im.Fns[e.Method] == nil {
					note(f)
				}
			}
		}
	}
	if n != 1 || fd.Item.Sig.SelfParam == nil {
		return
	}
	forced := ck.forcedOuterRefs(typeParamNames(&fd.Item.Sig.Generics), e.Turbo)
	if forced == nil {
		return
	}
	for i, prm := range fd.Item.Sig.Params {
		if i < len(e.Args) {
			ck.forcedBorrow(forced, prm.Type, e.Args[i])
		}
	}
}

// fnMutCall checks a call of the local callee names: calling an FnMut
// value (a closure that writes or mutably borrows its captures, or a
// parameter bounded by FnMut) borrows it mutably, so a binding not
// declared mut is E0596. The call also makes an enclosing closure FnMut.
func (ck *checker) fnMutCall(callee *syntax.PathExpr) {
	i := ck.varIdx(callee)
	if i < 0 {
		return
	}
	v := &ck.vars[i]
	v.mutUsed = true // calling a closure local may need `mut` (FnMut)
	if ck.fnMutCallRefCheck(callee, v) {
		return
	}
	if !ck.mutClosures[v.ty] && !ck.fnMutParam(v.ty) {
		return
	}
	ck.closureUnique(i, true)
	if v.immut {
		ck.errorf(startPos(callee), "E0596", "cannot borrow `%s` as mutable, as it is not declared as mutable", v.name)
	}
}

// fnMutParam reports whether t is a type parameter in scope bounded by
// FnMut and not by Fn.
func (ck *checker) fnMutParam(t *Ty) bool {
	if t == nil || t.K != TyParam {
		return false
	}
	fnMut := false
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, t.Name) {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
			case "FnMut":
				fnMut = true
			case "Fn":
				return false
			}
		}
	}
	return fnMut
}

// recvConflicts reports a method call whose arguments take a mutable
// borrow of the receiver place while it is borrowed for the call. A
// `&mut self` receiver is a two-phase borrow: shared reads in the
// arguments are fine, a nested `&mut self` call or `&mut place` on an
// overlapping place is E0499. A `&self` method of a crate type on an
// owned local conflicts with a nested mutable call (E0502).
func (ck *checker) recvConflicts(e *syntax.MethodCallExpr, recvMut, recvShared bool) {
	if ck.flow.moved == nil || !recvMut && !recvShared {
		return
	}
	ri, rp := ck.placePath(e.Recv)
	if ri < 0 {
		return
	}
	viaRef := ck.vars[ri].ty.known() && ck.vars[ri].ty.Def == refDef
	if recvShared && (viaRef || len(rp) > 0 && rp[0] == "*") {
		return
	}
	name := placeName(ck.vars[ri].name, rp)
	if viaRef && len(rp) == 0 {
		name = "*" + name
	}
	if recvMut {
		// An argument that is a shared borrow of the receiver's place (a
		// borrowing method called on it) lives into the call, which then
		// borrows the receiver mutably: `self.foo(self.bar())`.
		for _, a := range e.Args {
			if mc, ok := unparenExpr(a).(*syntax.MethodCallExpr); ok && ck.sharedBorrowCall(mc, ri, rp) {
				ck.errorf(startPos(e.Recv), "E0502", "cannot borrow `%s` as mutable because it is also borrowed as immutable", name)
				return
			}
			if cl, ok := unparenExpr(a).(*syntax.ClosureExpr); ok && !cl.Move && !cl.Async {
				for _, l := range ck.preciseCaptureLoans(cl, len(ck.vars)) {
					if l.target == ri && overlaps(l.path, rp) {
						if l.closureUnique {
							ck.errorf(cl.Pos, "E0500", "closure requires unique access to `%s` but it is already borrowed", name)
						} else if l.mut {
							ck.errorf(cl.Pos, "E0499", "cannot borrow `%s` as mutable more than once at a time", name)
						} else {
							ck.errorf(startPos(e.Recv), "E0502", "cannot borrow `%s` as mutable because it is also borrowed as immutable", name)
						}
						return
					}
				}
			}
		}
	}
	for _, a := range e.Args {
		visitSyntax(a, func(n any) bool {
			switch x := n.(type) {
			case *syntax.ClosureExpr:
				return false
			case *syntax.MethodCallExpr:
				i, p := ck.placePath(x.Recv)
				if i != ri || !overlaps(p, rp) {
					return true
				}
				if t := ck.exprTys[x.Recv]; !ck.needsMutSelf(derefBase(t), x.Method) {
					return true
				}
				if recvMut {
					ck.errorf(startPos(x), "E0499", "cannot borrow `%s` as mutable more than once at a time", name)
				} else {
					ck.errorf(startPos(x), "E0502", "cannot borrow `%s` as mutable because it is also borrowed as immutable", name)
				}
				return false
			case *syntax.RefExpr:
				if !x.Mut || x.Raw {
					return true
				}
				i, p := ck.placePath(x.X)
				if i != ri || !overlaps(p, rp) {
					return true
				}
				if recvMut {
					ck.errorf(startPos(e.Recv), "E0499", "cannot borrow `%s` as mutable more than once at a time", name)
					ck.errorf(startPos(x), "E0499", "cannot borrow `%s` as mutable more than once at a time", name)
				} else {
					ck.errorf(startPos(x), "E0502", "cannot borrow `%s` as mutable because it is also borrowed as immutable", name)
				}
				return false
			}
			return true
		})
	}
}

// sharedBorrowCall reports whether method call mc, on a place overlapping
// local ri's path rp, returns a value that keeps a shared borrow of that
// place: a std borrowing method (stdBorrowMethods) of a std collection, or a
// user `&self` method returning a reference with an elided lifetime.
func (ck *checker) sharedBorrowCall(mc *syntax.MethodCallExpr, ri int, rp []string) bool {
	i, p := ck.placePath(mc.Recv)
	if i != ri || !overlaps(p, rp) {
		return false
	}
	b := derefBase(ck.exprTys[mc.Recv])
	if !b.known() {
		return false
	}
	d := b.Def
	switch {
	case d == vecDef || d == stringDef || d == strDef || d == sliceDef || d == arrayDef ||
		d.Kind == TDNative && stdCollections[d.Name]:
		mut, ok := stdBorrowMethods[mc.Method]
		return ok && !mut && !ck.in.g.userMethods[mc.Method]
	case (d.Kind == TDStruct || d.Kind == TDEnum) && d.Mod != nil && d.Mod.Crate == ck.in.g.main:
		var m *methodRef
		ck.quiet(func() { m = ck.in.staticMethodOf(d, mc.Method) })
		if m == nil || m.fn == nil || len(m.alts) > 0 || m.fn.Item == nil {
			return false
		}
		sig := &m.fn.Item.Sig
		sp := sig.SelfParam
		if sp == nil || !sp.Ref || sp.Mut || sp.Type != nil {
			return false
		}
		rt, ok := sig.Ret.(*syntax.RefType)
		return ok && rt.Lifetime == ""
	}
	return false
}

// reborrowConflicts reports E0502 for a call of the user function fd that
// passes the same `&mut` local both to a `&mut` parameter (an implicit
// reborrow) and to a `&` parameter: `borrow2(x, x)`.
func (ck *checker) reborrowConflicts(fd *FnDef, e *syntax.CallExpr) {
	if ck.flow.moved == nil || fd.Item == nil || fd.Item.Sig.SelfParam != nil || len(fd.Item.Sig.Params) != len(e.Args) {
		return
	}
	ps := fd.Item.Sig.Params
	for i, a := range e.Args {
		pt, ok := ps[i].Type.(*syntax.RefType)
		if !ok || !pt.Mut {
			continue
		}
		idx := ck.varIdx(unparenExpr(a))
		if idx < 0 || !ck.vars[idx].ty.known() || ck.vars[idx].ty.Def != refDef || !ck.vars[idx].ty.Mut {
			continue
		}
		for j, b := range e.Args {
			if j == i || ck.varIdx(unparenExpr(b)) != idx {
				continue
			}
			if qt, ok := ps[j].Type.(*syntax.RefType); ok && !qt.Mut {
				ck.errorf(startPos(e), "E0502", "cannot borrow `*%s` as mutable because it is also borrowed as immutable", ck.vars[idx].name)
				return
			}
		}
	}
}

// refSelfMethod reports whether name is an inherent `&self` method of a
// crate type t (the only method of that name among its inherent impls).
func (ck *checker) refSelfMethod(t *Ty, name string) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	if d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return false
	}
	found := false
	for _, im := range d.Impls {
		if im.Trait != nil {
			continue
		}
		f, ok := im.Fns[name]
		if !ok || !f.HasSelf() {
			continue
		}
		sp := f.Item.Sig.SelfParam
		if !sp.Ref || sp.Mut || sp.Type != nil || found {
			return false
		}
		found = true
	}
	return found
}

// indexMutConflicts reports E0502 for a place used mutably (assigned,
// borrowed &mut, or the receiver of a &mut self method) that indexes a
// local through IndexMut (a Vec, VecDeque, String or map) with an index
// expression reading the same local: IndexMut borrows the container
// mutably before the index is evaluated, without a two-phase exception.
func (ck *checker) indexMutConflicts(place syntax.Expr) {
	if ck.flow.moved == nil {
		return
	}
	for {
		switch x := place.(type) {
		case *syntax.ParenExpr:
			place = x.X
			continue
		case *syntax.FieldExpr:
			place = x.X
			continue
		case *syntax.UnaryExpr:
			if x.Op != "*" {
				return
			}
			place = x.X
			continue
		case *syntax.IndexExpr:
			if bt := derefBase(ck.exprTys[x.X]); overloadedIndex(bt) {
				if i, p := ck.placePath(x.X); i >= 0 {
					if r := ck.readOf(x.Index, i, p); r != nil {
						ck.errorf(startPos(r), "E0502", "cannot borrow `%s` as immutable because it is also borrowed as mutable", ck.vars[i].name)
						return
					}
				}
			}
			place = x.X
			continue
		}
		return
	}
}

// overloadedIndex reports whether indexing t goes through Index/IndexMut.
func overloadedIndex(t *Ty) bool {
	if !t.known() {
		return false
	}
	switch d := t.Def; {
	case d == vecDef || d == stringDef:
		return true
	case d.Kind == TDNative:
		switch d.Name {
		case "VecDeque", "HashMap", "BTreeMap":
			return true
		}
	}
	return false
}

// readOf returns the first read in e (outside closures) of a place rooted
// at local i overlapping path p, or nil.
func (ck *checker) readOf(e syntax.Expr, i int, p []string) syntax.Expr {
	var found syntax.Expr
	visitSyntax(e, func(n any) bool {
		if found != nil {
			return false
		}
		switch x := n.(type) {
		case *syntax.ClosureExpr:
			return false
		case *syntax.PathExpr, *syntax.FieldExpr, *syntax.IndexExpr, *syntax.UnaryExpr:
			ex := x.(syntax.Expr)
			if j, q := ck.placePath(ex); j >= 0 {
				// The outermost place expression names what is read.
				if j == i && overlaps(p, q) {
					found = ex
				}
				if _, isIdx := x.(*syntax.IndexExpr); !isIdx {
					return false
				}
			}
		}
		return found == nil
	})
	return found
}
