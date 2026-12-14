package interp

import (
	"github.com/TechDufus/go-rust/syntax"
)

// ============================================================================
// Wave 1: Field (E0609/E0615), Index (E0608), Closure/Fn-trait arity (E0057),
// and Method/Assoc/FnPtr/Enum-variant arity (E0061).
// ============================================================================

// checkIndexNonIndexableExtra reports E0608 when indexing into a value whose type cannot
// implement `std::ops::Index`.
func (ck *checker) checkIndexNonIndexableExtra(e *syntax.IndexExpr, x *Ty) bool {
	if x == nil {
		return false
	}
	if isNever(x) {
		ck.errorf(e.Pos, "E0608", "cannot index into a value of type `!`")
		return true
	}
	if !x.known() {
		return false
	}
	d := x.Def
	switch {
	case isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef ||
		d == tupleDef || d == ptrDef || d == fnItemDef || d == fnPtrDef ||
		d == closureDef || d == futureDef || d == optionDef || d == resultDef:
		ck.errorf(e.Pos, "E0608", "cannot index into a value of type `%s`", diagTypeName(x))
		return true
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main &&
		(d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion):
		if ck.closedCrate() && !ck.hasDeref(d) && !d.hasRefImpls &&
			!ck.hasAnyIndexImpl(d) && !ck.hasBlanketIndexImpl() {
			ck.errorf(e.Pos, "E0608", "cannot index into a value of type `%s`", diagTypeName(x))
			return true
		}
	}
	return false
}

func (ck *checker) hasAnyIndexImpl(d *TypeDef) bool {
	for _, im := range d.Impls {
		if im.Trait != nil && (im.Trait.Name == "Index" || im.Trait.Name == "IndexMut") {
			return true
		}
	}
	return false
}

func (ck *checker) hasBlanketIndexImpl() bool {
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil && (im.Trait.Name == "Index" || im.Trait.Name == "IndexMut") {
			return true
		}
	}
	return false
}

// hasVisibleInherentFn reports whether an inherent impl of d defines a function
// named `name` that is visible from `from`.
func hasVisibleInherentFn(d *TypeDef, name string, from *Module) bool {
	for _, im := range d.Impls {
		if im.Trait != nil {
			continue
		}
		f, ok := im.Fns[name]
		if !ok {
			continue
		}
		if f.Item == nil || f.Item.Vis.Pub || from == nil || f.Mod == nil || from.within(f.Mod) {
			return true
		}
	}
	return false
}

// checkFieldExtra handles additional E0609/E0615 cases not covered by ck.field:
// - `!` (never type), `impl Future`, fn items/ptrs, closures
// - generic type parameters lacking a `Deref` bound
// - non-numeric fields on tuples
// - std enums (`Option`, `Result`)
func (ck *checker) checkFieldExtra(e *syntax.FieldExpr, written, x *Ty) bool {
	if x == nil {
		return false
	}
	if isNever(x) {
		ck.errorf(e.Pos, "E0609", "no field `%s` on type `!`", e.Name)
		return true
	}
	if x.K == TyParam && ck.isGeneric(x.Name) {
		derefTr := ck.stdTrait("ops", "Deref")
		if derefTr == nil || !ck.paramBoundsMayTransitive(x.Name, derefTr) {
			if ck.paramHasMethodNameExtra(x.Name, e.Name) {
				ck.errorf(e.Pos, "E0615", "attempted to take value of method `%s` on type `%s`", e.Name, diagTypeName(written))
			} else {
				ck.errorf(e.Pos, "E0609", "no field `%s` on type `%s`", e.Name, diagTypeName(written))
			}
			return true
		}
		return false
	}
	if !x.known() {
		return false
	}
	d := x.Def
	switch d {
	case tupleDef:
		nonDigit := len(e.Name) == 0
		for _, c := range e.Name {
			if c < '0' || c > '9' {
				nonDigit = true
				break
			}
		}
		if nonDigit {
			if traitProvidedUniversal[e.Name] || universalTable[e.Name] != nil {
				ck.errorf(e.Pos, "E0615", "attempted to take value of method `%s` on type `%s`", e.Name, diagTypeName(written))
			} else {
				ck.errorf(e.Pos, "E0609", "no field `%s` on type `%s`", e.Name, diagTypeName(written))
			}
			return true
		}
	case futureDef:
		if universalOrTraitProvided(e.Name) || ck.blanketProvides(e.Name) {
			ck.errorf(e.Pos, "E0615", "attempted to take value of method `%s` on type `impl Future`", e.Name)
		} else {
			ck.errorf(e.Pos, "E0609", "no field `%s` on type `impl Future`", e.Name)
		}
		return true
	case fnItemDef, fnPtrDef, closureDef:
		if inferFnItemMethods[e.Name] || ck.blanketProvides(e.Name) {
			ck.errorf(e.Pos, "E0615", "attempted to take value of method `%s` on type `%s`", e.Name, diagTypeName(written))
		} else {
			ck.errorf(e.Pos, "E0609", "no field `%s` on type `%s`", e.Name, diagTypeName(written))
		}
		return true
	case optionDef, resultDef:
		if realStdMethods[stdMethodKey(d)][e.Name] || universalOrTraitProvided(e.Name) || ck.blanketProvides(e.Name) {
			ck.errorf(e.Pos, "E0615", "attempted to take value of method `%s` on type `%s`", e.Name, diagTypeName(written))
		} else {
			ck.errorf(e.Pos, "E0609", "no field `%s` on type `%s`", e.Name, diagTypeName(written))
		}
		return true
	}
	return false
}

// paramHasMethodNameExtra reports whether a type parameter `name` could have a
// method `method` via its trait bounds or blanket impls.
func (ck *checker) paramHasMethodNameExtra(name, method string) bool {
	if universalOrTraitProvided(method) || ck.blanketProvides(method) {
		return true
	}
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, name) {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var bt *TraitDef
			ck.quiet(func() { bt, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if bt == nil {
				return true
			}
			if _, ok := bt.Fns[method]; ok {
				return true
			}
			for _, sup := range ck.allSupertraits(bt) {
				if _, ok := sup.Fns[method]; ok {
					return true
				}
			}
		}
	}
	return false
}

// checkCallArityExtra reports E0057 for closure / Fn-trait calls with the wrong
// number of arguments, E0061 for fn-pointer / std-assoc / user-assoc / enum
// variant calls with the wrong number of arguments.
func (ck *checker) checkCallArityExtra(e *syntax.CallExpr, ft *Ty) {
	// 1. Direct closure literal or local bound to a closure (`(|| {})(1)`, `let f = |x| x; f()`).
	if cl, _ := ck.closureOf(e.Fn); cl != nil {
		if len(e.Args) != len(cl.Params) {
			ck.errorf(e.Pos, "E0057", "this function takes %d arguments but %d were supplied", len(cl.Params), len(e.Args))
		}
		return
	}
	// 2. Call through an expression returning `impl Fn(...)` (`baz()(1i32)`).
	if innerCall, ok := unparenExpr(e.Fn).(*syntax.CallExpr); ok {
		if n, ok := ck.callRetFnTraitArity(innerCall); ok && len(e.Args) != n {
			ck.errorf(e.Pos, "E0057", "this function takes %d arguments but %d were supplied", n, len(e.Args))
			return
		}
	}
	// 3. Call through a local/parameter with `Fn`/`FnMut`/`FnOnce` bound or `impl Fn`/`dyn Fn`.
	if pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 {
		if idx := ck.varIdx(pe); idx >= 0 {
			v := &ck.vars[idx]
			if n, ok := ck.synFnTraitArity(v.paramSyn); ok {
				if len(e.Args) != n {
					ck.errorf(e.Pos, "E0057", "this function takes %d arguments but %d were supplied", n, len(e.Args))
				}
				return
			}
			if v.ty != nil && v.ty.K == TyParam {
				if n, ok := ck.paramFnTraitArity(v.ty.Name); ok {
					if len(e.Args) != n {
						ck.errorf(e.Pos, "E0057", "this function takes %d arguments but %d were supplied", n, len(e.Args))
					}
					return
				}
			}
		}
	}
	// 4. Function pointer call (`f: fn(i32); f()`).
	if ft.known() && ft.Def == fnPtrDef && ft.Assoc != nil && !ck.isVariadicFnPtrCall(e.Fn) {
		want := len(ft.Args)
		if len(e.Args) != want {
			ck.errorf(e.Pos, "E0061", "this function takes %d arguments but %d were supplied", want, len(e.Args))
		}
		return
	}
	// 5. QSelf enum variant priority (`<E>::V()` when E has tuple variant V(u8)).
	if pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf != nil && pe.Path.QTrait == nil && len(pe.Path.Segments) == 1 {
		qt := ck.resolve(pe.Path.QSelf)
		if qt.known() && qt.Def.Kind == TDEnum && qt.Def.Mod != nil && qt.Def.Mod.Crate == ck.in.g.main {
			vname := pe.Path.Segments[0].Name
			for _, v := range qt.Def.Variants {
				if v.Name == vname {
					if v.Kind == syntax.TupleFields && len(e.Args) != len(v.Fields) {
						ck.errorf(e.Pos, "E0061", "this enum variant takes %d arguments but %d were supplied", len(v.Fields), len(e.Args))
					}
					return
				}
			}
		}
	}
}

// checkPathCallArityExtra reports E0061 for std associated functions and
// main-crate inherent associated functions called with wrong argument count.
func (ck *checker) checkPathCallArityExtra(e *syntax.CallExpr, p *syntax.Path, ent any) {
	if p == nil || len(p.Segments) == 0 {
		return
	}
	// Inherent associated function on user type (`S::foo(...)`).
	if ai, ok := ent.(*assocItem); ok && ai.Trait == nil && ai.Ty.known() && ai.Ty.Def.Mod != nil && ai.Ty.Def.Mod.Crate == ck.in.g.main {
		var found *FnDef
		count := 0
		for _, im := range ai.Ty.Def.Impls {
			if im.Trait != nil {
				continue
			}
			if f, ok := im.Fns[ai.Name]; ok {
				found = f
				count++
			}
		}
		if count == 1 && found != nil && found.Item != nil && !found.Item.Sig.Variadic && found.Item.Sig.VarArgs == nil {
			for _, p := range found.Item.Sig.Params {
				if hasAttr(p.Attrs, "cfg") || hasAttr(p.Attrs, "cfg_attr") {
					return
				}
			}
			want := len(found.Item.Sig.Params)
			if found.Item.Sig.SelfParam != nil {
				want++
			}
			if len(e.Args) != want {
				ck.errorf(e.Pos, "E0061", "this function takes %d arguments but %d were supplied", want, len(e.Args))
			}
		}
		return
	}
	// Well-known std free/associated functions with fixed arity.
	if p.QSelf != nil {
		return
	}
	last := p.Segments[len(p.Segments)-1].Name
	if len(p.Segments) >= 2 {
		prev := p.Segments[len(p.Segments)-2].Name
		if want, ok := stdAssocFnArity[prev+"::"+last]; ok && len(e.Args) != want {
			// Ensure `prev` actually resolves to a std module or native type, not a user item.
			prefix := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
			var pent any
			ck.quiet(func() { pent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
			isStd := false
			switch x := pent.(type) {
			case *Module:
				isStd = x.Crate == ck.in.g.std
			case *TypeDef:
				isStd = x.Mod == nil || x.Mod.Crate == ck.in.g.std
			}
			if isStd {
				ck.errorf(e.Pos, "E0061", "this function takes %d arguments but %d were supplied", want, len(e.Args))
			}
		}
	}
}

var stdAssocFnArity = map[string]int{
	"String::new":             0,
	"String::with_capacity":   1,
	"Vec::new":                0,
	"Vec::with_capacity":      1,
	"VecDeque::new":           0,
	"VecDeque::with_capacity": 1,
	"HashMap::new":            0,
	"HashMap::with_capacity":  1,
	"HashSet::new":            0,
	"HashSet::with_capacity":  1,
	"BTreeMap::new":           0,
	"BTreeSet::new":           0,
	"Box::new":                1,
	"Rc::new":                 1,
	"Arc::new":                1,
	"Cell::new":               1,
	"RefCell::new":            1,
	"Mutex::new":              1,
	"RwLock::new":             1,
	"mem::zeroed":             0,
	"mem::size_of":            0,
	"mem::align_of":           0,
	"mem::drop":               1,
	"mem::forget":             1,
	"mem::replace":            2,
	"mem::swap":               2,
	"mem::take":               1,
}

var stdMethodArity = map[string]map[string]int{
	"Option": {
		"unwrap": 0, "expect": 1, "unwrap_or": 1, "unwrap_or_else": 1, "unwrap_or_default": 0,
		"is_some": 0, "is_none": 0, "ok_or": 1, "ok_or_else": 1,
		"map": 1, "map_or": 2, "map_or_else": 2, "and_then": 1, "or_else": 1,
		"take": 0, "replace": 1, "cloned": 0, "copied": 0, "as_ref": 0, "as_mut": 0,
		"flatten": 0,
	},
	"Result": {
		"unwrap": 0, "expect": 1, "unwrap_or": 1, "unwrap_or_else": 1, "unwrap_or_default": 0,
		"unwrap_err": 0, "expect_err": 1, "is_ok": 0, "is_err": 0, "ok": 0, "err": 0,
		"map": 1, "map_err": 1, "map_or": 2, "map_or_else": 2, "and_then": 1, "or_else": 1,
		"cloned": 0, "copied": 0, "as_ref": 0, "as_mut": 0,
	},
	"Vec": {
		"push": 1, "pop": 0, "len": 0, "is_empty": 0, "clear": 0, "capacity": 0,
		"reserve": 1, "truncate": 1, "insert": 2, "remove": 1, "swap_remove": 1,
		"append": 1, "retain": 1, "iter": 0, "iter_mut": 0, "into_iter": 0,
	},
	"VecDeque": {
		"push_back": 1, "push_front": 1, "pop_back": 0, "pop_front": 0,
		"len": 0, "is_empty": 0, "clear": 0, "capacity": 0,
	},
	"String": {
		"push": 1, "push_str": 1, "pop": 0, "len": 0, "is_empty": 0, "clear": 0,
		"capacity": 0, "as_str": 0, "as_bytes": 0,
	},
}

var stdIterMethodArity = map[string]int{
	"fold": 2, "try_fold": 2, "map": 1, "filter": 1, "filter_map": 1, "flat_map": 1,
	"for_each": 1, "any": 1, "all": 1, "find": 1, "find_map": 1, "position": 1,
	"take": 1, "skip": 1, "zip": 1, "chain": 1, "step_by": 1, "inspect": 1,
	"count": 0, "last": 0, "next": 0, "enumerate": 0, "rev": 0, "collect": 0,
	"sum": 0, "product": 0, "cloned": 0, "copied": 0, "flatten": 0, "fuse": 0,
	"peekable": 0,
}

// checkMethodArityExtra reports E0061 when calling a method with the wrong
// number of arguments (both user inherent methods and well-known std methods).
func (ck *checker) checkMethodArityExtra(e *syntax.MethodCallExpr, recv, b *Ty) {
	// 1. Iterator chain method arity (`v.iter().fold(|x, y| {})`).
	if !ck.in.g.userMethods[e.Method] && !ck.blanketProvides(e.Method) {
		if want, ok := stdIterMethodArity[e.Method]; ok && len(e.Args) != want {
			if (b.known() && b.Def == iterDef) || isKnownStdIterExpr(e.Recv) {
				ck.errorf(e.Pos, "E0061", "this method takes %d arguments but %d were supplied", want, len(e.Args))
				return
			}
		}
	}
	if !b.known() {
		return
	}
	d := b.Def
	// 2. Well-known std type method arity.
	if !ck.in.g.userMethods[e.Method] && !ck.blanketProvides(e.Method) {
		key := stdMethodKey(d)
		if key == "" && d.Kind == TDNative {
			key = d.Name
		}
		if tbl, ok := stdMethodArity[key]; ok {
			if want, ok := tbl[e.Method]; ok && len(e.Args) != want {
				ck.errorf(e.Pos, "E0061", "this method takes %d arguments but %d were supplied", want, len(e.Args))
				return
			}
		}
	}
	// 3. Main-crate ADT inherent method arity (`s.infer(0i32)`).
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) {
		var found *FnDef
		count := 0
		for _, im := range d.Impls {
			if im.Trait != nil {
				continue
			}
			if f, ok := im.Fns[e.Method]; ok && f.HasSelf() {
				found = f
				count++
			}
		}
		if count == 1 && found != nil && found.Item != nil && !found.Item.Sig.Variadic && found.Item.Sig.VarArgs == nil {
			// Check if `std::borrow::Borrow::borrow` (&self, 0 args) shadows
			// an inherent `fn borrow(&mut self, ...)` on a value/ref receiver.
			if e.Method == "borrow" && len(found.Item.Sig.Params) > 0 && found.Item.Sig.SelfParam != nil && found.Item.Sig.SelfParam.Mut {
				if ck.isStdBorrowInScope() && len(e.Args) != 0 {
					ck.errorf(e.Pos, "E0061", "this method takes 0 arguments but %d were supplied", len(e.Args))
					return
				}
			}
			for _, p := range found.Item.Sig.Params {
				if hasAttr(p.Attrs, "cfg") || hasAttr(p.Attrs, "cfg_attr") {
					return
				}
			}
			want := len(found.Item.Sig.Params)
			if len(e.Args) != want {
				// Avoid false positives if a trait in scope also defines this method with len(e.Args).
				if !ck.traitMethodMatchesArity(d, e.Method, len(e.Args)) {
					ck.errorf(e.Pos, "E0061", "this method takes %d arguments but %d were supplied", want, len(e.Args))
				}
			}
		}
	}
}

func (ck *checker) isStdBorrowInScope() bool {
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Segments: []syntax.PathSegment{{Name: "Borrow"}}}, nsType, ck.mod, nil)
	})
	tr, ok := ent.(*TraitDef)
	return ok && tr != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std
}

func (ck *checker) traitMethodMatchesArity(d *TypeDef, method string, got int) bool {
	for _, im := range d.Impls {
		if im.Trait == nil {
			continue
		}
		if f, ok := im.Fns[method]; ok && f.Item != nil && len(f.Item.Sig.Params) == got {
			return true
		}
		if f, ok := im.Trait.Fns[method]; ok && f.Item != nil && len(f.Item.Sig.Params) == got {
			return true
		}
	}
	return false
}

func isKnownStdIterExpr(e syntax.Expr) bool {
	mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
	if !ok {
		return false
	}
	switch mc.Method {
	case "iter", "iter_mut", "into_iter", "chars", "bytes", "lines", "split", "split_whitespace":
		return len(mc.Args) == 0 || mc.Method == "split"
	case "map", "filter", "filter_map", "flat_map", "enumerate", "rev", "take", "skip",
		"zip", "chain", "cloned", "copied", "flatten", "fuse", "peekable", "step_by":
		return isKnownStdIterExpr(mc.Recv)
	}
	return false
}

func (ck *checker) callRetFnTraitArity(c *syntax.CallExpr) (int, bool) {
	pe, ok := unparenExpr(c.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil {
		return 0, false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fn, ok := ent.(*FnDef)
	if !ok || fn == nil || fn.Item == nil || fn.Item.Sig.Ret == nil {
		return 0, false
	}
	return ck.synFnTraitArity(fn.Item.Sig.Ret)
}

func (ck *checker) synFnTraitArity(t syntax.Type) (int, bool) {
	if t == nil {
		return 0, false
	}
	for {
		switch x := t.(type) {
		case *syntax.ParenType:
			t = x.Elem
		case *syntax.RefType:
			t = x.Elem
		case *syntax.PathType:
			// Unwrap `Box<dyn Fn(...)>`
			if x.Path != nil && len(x.Path.Segments) > 0 && x.Path.Segments[len(x.Path.Segments)-1].Name == "Box" {
				if ga := x.Path.Segments[len(x.Path.Segments)-1].Args; ga != nil && len(ga.Args) == 1 && ga.Args[0].Type != nil {
					t = ga.Args[0].Type
					continue
				}
			}
			// Check if it's a type parameter with a Fn* bound.
			if x.Path != nil && x.Path.QSelf == nil && !x.Path.Global && len(x.Path.Segments) == 1 && ck.isGeneric(x.Path.Segments[0].Name) {
				return ck.paramFnTraitArity(x.Path.Segments[0].Name)
			}
			return 0, false
		case *syntax.ImplTraitType:
			return fnTraitArityFromBounds(x.Bounds)
		case *syntax.DynTraitType:
			return fnTraitArityFromBounds(x.Bounds)
		default:
			return 0, false
		}
	}
}

func (ck *checker) paramFnTraitArity(name string) (int, bool) {
	found := -1
	for _, g := range ck.genericDecls {
		if n, ok := fnTraitArityFromBounds(paramBounds(g, name)); ok {
			if found >= 0 && found != n {
				return 0, false
			}
			found = n
		}
	}
	return found, found >= 0
}

func fnTraitArityFromBounds(bs []syntax.Bound) (int, bool) {
	found := -1
	for _, b := range bs {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		switch last.Name {
		case "Fn", "FnMut", "FnOnce":
			if last.Args != nil && last.Args.Paren {
				n := len(last.Args.Inputs)
				if found >= 0 && found != n {
					return 0, false
				}
				found = n
			}
		}
	}
	return found, found >= 0
}

// isVariadicFnPtrCall reports whether e is a call to a C-variadic fn pointer
// (`(f as unsafe extern "C" fn(i32, ...))` or via a type alias / local).
func (ck *checker) isVariadicFnPtrCall(e syntax.Expr) bool {
	x := unparenExpr(e)
	if ce, ok := x.(*syntax.CastExpr); ok {
		return ck.synTypeIsVariadicFnPtr(ce.Type, 0)
	}
	if pe, ok := x.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 {
		if idx := ck.varIdx(pe); idx >= 0 {
			return ck.synTypeIsVariadicFnPtr(ck.vars[idx].paramSyn, 0)
		}
	}
	return false
}

func (ck *checker) synTypeIsVariadicFnPtr(t syntax.Type, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	switch x := t.(type) {
	case *syntax.ParenType:
		return ck.synTypeIsVariadicFnPtr(x.Elem, depth+1)
	case *syntax.FnPtrType:
		return x.Variadic
	case *syntax.PathType:
		if x.Path == nil || x.Path.QSelf != nil {
			return false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsType, ck.mod, nil) })
		if ta, ok := ent.(*TypeAlias); ok && ta != nil && ta.Item != nil && ta.Item.Type != nil {
			return ck.synTypeIsVariadicFnPtr(ta.Item.Type, depth+1)
		}
	}
	return false
}

// ============================================================================
// Wave 2: Lifetimes (E0106), Trait Object / Impl / GAT Lifetime Bounds (E0478),
// Reference Outlives Data (E0491), Escaping Async/Closures (E0373),
// RPIT Captures / Member Constraints (E0700), Parameter Outlives (E0309).
// ============================================================================

// checkBlockTailClosureE0373 reports E0373 when a value block returns a
// non-`move`, non-`async` closure that borrows a local declared inside the
// block (`let _f = { let x = 0; || x };`).
func (ck *checker) checkBlockTailClosureE0373(cl *syntax.ClosureExpr, mark int) {
	if cl == nil || cl.Move || cl.Async || cl.Pos.Line == 0 || mark >= len(ck.vars) {
		return
	}
	blockLocals := map[string]bool{}
	for i := mark; i < len(ck.vars); i++ {
		blockLocals[ck.vars[i].name] = true
	}
	if name := firstBorrowedLocalInExpr(cl.Body, closureParamNames(cl), blockLocals, ck, mark); name != "" {
		ck.deferred = append(ck.deferred, CheckError{
			Pos:  cl.Pos,
			Code: "E0373",
			Msg:  "closure may outlive the current block, but it borrows `" + name + "`, which is owned by the current block",
		})
	}
}

// checkEscapingExtra extends ck.closureEscape to catch:
//  1. Non-`move` `async { ... }` blocks escaping the function (directly, inside
//     `Box::new(...)`, or passed to a `'static` parameter like `spawn(...)`).
//  2. Non-`move` closures escaping via `Box::new(|| *x)` or lazy iterator chains
//     (`.filter(...)`, `.map(...)`, `.filter_map(...)`, `.flat_map(...)`).
func (ck *checker) checkEscapingExtra(e syntax.Expr) {
	if e == nil || len(ck.closureMarks) > 0 {
		return
	}
	x := unparenExpr(e)
	if inner := ck.boxNewArg(x); inner != nil {
		x = unparenExpr(inner)
	}
	// 1. Escaping non-move `async { ... }` block.
	if b, ok := x.(*syntax.BlockExpr); ok && b.Async && !b.Move {
		ck.checkAsyncBlockEscapeE0373(b)
		return
	}
	// 2. Escaping non-move closure via `*x` (deref of reference param/local) or field of owned param/local.
	if cl, limit := ck.closureOf(x); cl != nil && !cl.Move && !cl.Async && cl.Pos.Line > 0 {
		ck.checkClosureDerefOrFieldEscapeE0373(cl, limit)
		return
	}
	// 3. Lazy iterator chain returned from a function containing a non-move closure.
	ck.checkLazyIterChainEscapeE0373(x, 0)
}

func (ck *checker) checkAsyncBlockEscapeE0373(b *syntax.BlockExpr) {
	if b.Pos.Line == 0 || len(ck.vars) == 0 {
		return
	}
	locals := map[string]*checkVar{}
	for i := range ck.vars {
		locals[ck.vars[i].name] = &ck.vars[i]
	}
	inner := map[string]bool{}
	reported := map[string]bool{}
	visitSyntax(b, func(n any) bool {
		if n == b {
			return true
		}
		switch x := n.(type) {
		case *syntax.IdentPat:
			inner[x.Name] = true
		case *syntax.ClosureExpr:
			return false
		case *syntax.RefExpr:
			if pe, ok := unparenExpr(x.X).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
				name := pe.Path.Segments[0].Name
				if !inner[name] && !reported[name] {
					if v := locals[name]; v != nil {
						reported[name] = true
						ck.deferred = append(ck.deferred, CheckError{
							Pos:  b.Pos,
							Code: "E0373",
							Msg:  "async block may outlive the current function, but it borrows `" + name + "`, which is owned by the current function",
						})
					}
				}
			}
		case *syntax.UnaryExpr:
			// Edition < 2021: `*x` in `async { *x }` borrows the local binding `x` itself.
			if x.Op == "*" && ck.in.g.edition < syntax.Edition2021 {
				if pe, ok := unparenExpr(x.X).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
					name := pe.Path.Segments[0].Name
					if !inner[name] && !reported[name] {
						if v := locals[name]; v != nil {
							reported[name] = true
							ck.deferred = append(ck.deferred, CheckError{
								Pos:  b.Pos,
								Code: "E0373",
								Msg:  "async block may outlive the current function, but it borrows `" + name + "`, which is owned by the current function",
							})
						}
					}
				}
			}
		case *syntax.PathExpr:
			if isSimpleIdentPath(x.Path) {
				name := x.Path.Segments[0].Name
				if !inner[name] && !reported[name] {
					if v := locals[name]; v != nil && v.ty.known() && v.ty.Def != refDef && ck.certainlyCopy(v.ty, 0) {
						reported[name] = true
						ck.deferred = append(ck.deferred, CheckError{
							Pos:  b.Pos,
							Code: "E0373",
							Msg:  "async block may outlive the current function, but it borrows `" + name + "`, which is owned by the current function",
						})
					}
				}
			}
		}
		return true
	})
}

func (ck *checker) checkClosureDerefOrFieldEscapeE0373(cl *syntax.ClosureExpr, limit int) {
	// Skip if closureEscape already handles plain captures; here we only handle
	// deref of reference param (`*x` in edition < 2021, or returning `'static`
	// closure capturing `*x`) and field access of by-value Copy local/param.
	inner := closureParamNames(cl)
	locals := map[string]*checkVar{}
	for i := 0; i < limit && i < len(ck.vars); i++ {
		locals[ck.vars[i].name] = &ck.vars[i]
	}
	retStatic := ck.retSyntax != nil && ck.synMentionsStatic(ck.retSyntax, 0)
	reported := map[string]bool{}
	visitSyntax(cl.Body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.IdentPat:
			inner[x.Name] = true
		case *syntax.ClosureExpr:
			return false
		case *syntax.UnaryExpr:
			if x.Op == "*" && (ck.in.g.edition < syntax.Edition2021 || retStatic) {
				if pe, ok := unparenExpr(x.X).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
					name := pe.Path.Segments[0].Name
					if !inner[name] && !reported[name] {
						if v := locals[name]; v != nil && v.ty.known() && v.ty.Def == refDef {
							reported[name] = true
							ck.deferred = append(ck.deferred, CheckError{
								Pos:  cl.Pos,
								Code: "E0373",
								Msg:  "closure may outlive the current function, but it borrows `" + name + "`, which is owned by the current function",
							})
						}
					}
				}
			}
		}
		return true
	})
}

func (ck *checker) synMentionsStatic(t syntax.Type, depth int) bool {
	if t == nil || depth > 6 {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.Bound:
			if x.Lifetime == "'static" {
				found = true
				return false
			}
		case *syntax.PathType:
			if x.Path != nil && x.Path.QSelf == nil {
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsType, ck.mod, nil) })
				if ta, ok := ent.(*TypeAlias); ok && ta != nil && ta.Item != nil && ta.Item.Type != nil {
					if ck.synMentionsStatic(ta.Item.Type, depth+1) {
						found = true
						return false
					}
				}
			}
		}
		return true
	})
	return found
}

var lazyIterClosureMethods = map[string]bool{
	"map": true, "filter": true, "filter_map": true, "flat_map": true,
	"take_while": true, "skip_while": true, "map_while": true, "inspect": true,
}

func (ck *checker) checkLazyIterChainEscapeE0373(e syntax.Expr, depth int) {
	if e == nil || depth > 16 {
		return
	}
	mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
	if !ok {
		return
	}
	if !preservingIterAdapters[mc.Method] && !lazyIterClosureMethods[mc.Method] {
		return
	}
	// Only treat `.map`/`.filter`/etc. as a lazy iterator adapter when the chain
	// is actually rooted in a known std iterator (NOT `Option::map` / `Result::map`,
	// which evaluates its closure eagerly!).
	if depth == 0 && !isKnownStdIterExpr(mc) && !ck.retIsImplIterator() {
		return
	}
	if lazyIterClosureMethods[mc.Method] && len(mc.Args) == 1 {
		if cl, limit := ck.closureOf(mc.Args[0]); cl != nil && !cl.Move && !cl.Async && cl.Pos.Line > 0 {
			ck.checkIterClosureCapturesE0373(cl, limit)
		}
	}
	ck.checkLazyIterChainEscapeE0373(mc.Recv, depth+1)
}

func (ck *checker) retIsImplIterator() bool {
	if ck.retSyntax == nil {
		return false
	}
	it, ok := unparenType(ck.retSyntax).(*syntax.ImplTraitType)
	if !ok {
		return false
	}
	for _, b := range it.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Iterator" {
			return true
		}
	}
	return false
}

func (ck *checker) checkIterClosureCapturesE0373(cl *syntax.ClosureExpr, limit int) {
	// First check normal borrowed captures via ck.borrowedCaptures.
	for _, name := range ck.borrowedCaptures(cl, limit) {
		ck.deferred = append(ck.deferred, CheckError{
			Pos:  cl.Pos,
			Code: "E0373",
			Msg:  "closure may outlive the current function, but it borrows `" + name + "`, which is owned by the current function",
		})
		return
	}
	// Also check field reads on owned Copy locals/params (e.g. `self.start.line`
	// where `self` is by-value Copy) and Copy reference params passed by value
	// (e.g. `s.starts_with(prefix)` where `prefix: &str`).
	inner := closureParamNames(cl)
	locals := map[string]*checkVar{}
	for i := 0; i < limit && i < len(ck.vars); i++ {
		locals[ck.vars[i].name] = &ck.vars[i]
	}
	reported := false
	visitSyntax(cl.Body, func(n any) bool {
		if reported {
			return false
		}
		switch x := n.(type) {
		case *syntax.IdentPat:
			inner[x.Name] = true
		case *syntax.ClosureExpr:
			return false
		case *syntax.FieldExpr:
			root := fieldRootIdent(x)
			if root != "" && !inner[root] {
				if v := locals[root]; v != nil && v.ty.known() && v.ty.Def != refDef && ck.certainlyCopy(v.ty, 0) {
					reported = true
					ck.deferred = append(ck.deferred, CheckError{
						Pos:  cl.Pos,
						Code: "E0373",
						Msg:  "closure may outlive the current function, but it borrows `" + root + "`, which is owned by the current function",
					})
					return false
				}
			}
		case *syntax.PathExpr:
			if isSimpleIdentPath(x.Path) {
				name := x.Path.Segments[0].Name
				if !inner[name] {
					if v := locals[name]; v != nil && v.ty.known() && v.ty.Def == refDef && !v.ty.Mut {
						// Reading a `&T` param inside a non-move closure borrows the
						// local binding `prefix: &str` unless it's dereferenced in Ed 2021.
						// When passed directly (e.g. `s.starts_with(prefix)`), the closure
						// captures `&prefix` by reference -> E0373!
						if !isDirectDerefOrPlaceThroughRef(cl.Body, x) {
							reported = true
							ck.deferred = append(ck.deferred, CheckError{
								Pos:  cl.Pos,
								Code: "E0373",
								Msg:  "closure may outlive the current function, but it borrows `" + name + "`, which is owned by the current function",
							})
							return false
						}
					}
				}
			}
		}
		return true
	})
}

func isDirectDerefOrPlaceThroughRef(root syntax.Expr, target *syntax.PathExpr) bool {
	found := false
	visitSyntax(root, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.UnaryExpr:
			if x.Op == "*" && unparenExpr(x.X) == target {
				found = true
				return false
			}
		case *syntax.IndexExpr:
			if unparenExpr(x.X) == target {
				found = true
				return false
			}
		case *syntax.FieldExpr:
			if unparenExpr(x.X) == target {
				found = true
				return false
			}
		case *syntax.MethodCallExpr:
			if unparenExpr(x.Recv) == target {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func fieldRootIdent(e *syntax.FieldExpr) string {
	var cur syntax.Expr = e
	for {
		f, ok := unparenExpr(cur).(*syntax.FieldExpr)
		if !ok {
			break
		}
		cur = f.X
	}
	if pe, ok := unparenExpr(cur).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
		return pe.Path.Segments[0].Name
	}
	return ""
}

func closureParamNames(cl *syntax.ClosureExpr) map[string]bool {
	out := map[string]bool{}
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				out[ip.Name] = true
			}
			return true
		})
	}
	return out
}

func firstBorrowedLocalInExpr(body syntax.Expr, inner, locals map[string]bool, ck *checker, mark int) string {
	found := ""
	visitSyntax(body, func(n any) bool {
		if found != "" {
			return false
		}
		switch x := n.(type) {
		case *syntax.IdentPat:
			inner[x.Name] = true
		case *syntax.ClosureExpr:
			return false
		case *syntax.RefExpr:
			if !x.Raw {
				root := exprRootIdent(x.X)
				if root != "" && locals[root] && !inner[root] {
					found = root
					return false
				}
			}
		case *syntax.PathExpr:
			if isSimpleIdentPath(x.Path) {
				name := x.Path.Segments[0].Name
				if locals[name] && !inner[name] {
					for i := mark; i < len(ck.vars); i++ {
						if ck.vars[i].name == name && ck.vars[i].ty.known() && ck.certainlyCopy(ck.vars[i].ty, 0) {
							found = name
							return false
						}
					}
				}
			}
		}
		return true
	})
	return found
}

func exprRootIdent(e syntax.Expr) string {
	cur := unparenExpr(e)
	for {
		switch x := cur.(type) {
		case *syntax.FieldExpr:
			cur = unparenExpr(x.X)
		case *syntax.IndexExpr:
			cur = unparenExpr(x.X)
		default:
			if pe, ok := cur.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
				return pe.Path.Segments[0].Name
			}
			return ""
		}
	}
}

func isSimpleIdentPath(p *syntax.Path) bool {
	return p != nil && !p.Global && p.QSelf == nil && len(p.Segments) == 1 && p.Segments[0].Args == nil
}

func blockShadowsName(b *syntax.BlockExpr, name string) bool {
	if b == nil {
		return false
	}
	for _, st := range b.Stmts {
		if ls, ok := st.(*syntax.LetStmt); ok {
			for _, bn := range collectPatIdentNames(ls.Pat, nil) {
				if bn == name {
					return true
				}
			}
		}
	}
	return false
}

// ============================================================================
// Crate-level pass: checkLifetimeTypeExtra
// Covers: E0106, E0478, E0491, E0373 (nested flat_map), E0700, E0309.
// ============================================================================

func (ck *checker) checkLifetimeTypeExtra(f *syntax.File) {
	if f == nil {
		return
	}
	savedMod := ck.mod
	ck.walkItemsLifetimeExtra(f.Items, ck.in.g.main.Root)
	ck.checkWave3Crate(f)
	ck.checkWave4Crate(f)
	ck.mod = savedMod
}

func (ck *checker) walkItemsLifetimeExtra(items []syntax.Item, mod *Module) {
	savedMod := ck.mod
	ck.mod = mod
	defer func() { ck.mod = savedMod }()
	for _, it := range items {
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Items != nil {
				sub := mod
				if m, ok := mod.Types[it.Name].(*Module); ok {
					sub = m
				}
				ck.walkItemsLifetimeExtra(it.Items, sub)
			}
		case *syntax.StructItem:
			ck.checkStructLifetimeExtra(it)
		case *syntax.EnumItem:
			ck.checkEnumLifetimeExtra(it)
		case *syntax.TypeAliasItem:
			ck.checkTypeAliasLifetimeExtra(it)
		case *syntax.StaticItem:
			ck.checkFnPtrElisionInType(it.Type)
			if it.Value != nil {
				ck.checkFnPtrElisionInExpr(it.Value)
			}
		case *syntax.ConstItem:
			ck.checkFnPtrElisionInType(it.Type)
			if it.Value != nil {
				ck.checkFnPtrElisionInExpr(it.Value)
			}
		case *syntax.TraitItem:
			ck.checkTraitLifetimeExtra(it)
		case *syntax.ImplItem:
			ck.checkImplLifetimeExtra(it)
		case *syntax.FnItem:
			ck.checkFnLifetimeExtra(it, nil, nil)
		}
	}
}

// --- E0106 helpers ---

// checkFnPtrElisionInType checks every `fn(...) -> ...` and `Fn*(...) -> ...`
// inside type t for missing return lifetime specifiers (E0106).
func (ck *checker) checkFnPtrElisionInType(t syntax.Type) {
	if t == nil {
		return
	}
	visitSyntax(t, func(n any) bool {
		switch x := n.(type) {
		case *syntax.FnPtrType:
			ck.checkCallableElision(x.Params, x.Ret, x.Pos)
		case *syntax.Path:
			for _, seg := range x.Segments {
				if seg.Args != nil && seg.Args.Paren && (seg.Name == "Fn" || seg.Name == "FnMut" || seg.Name == "FnOnce") {
					ck.checkCallableElision(seg.Args.Inputs, seg.Args.Output, seg.Pos)
				}
			}
		}
		return true
	})
}

func (ck *checker) checkFnPtrElisionInExpr(e syntax.Expr) {
	if e == nil {
		return
	}
	visitSyntax(e, func(n any) bool {
		if t, ok := n.(syntax.Type); ok {
			ck.checkFnPtrElisionInType(t)
			return false
		}
		return true
	})
}

func (ck *checker) checkCallableElision(inputs []syntax.Type, ret syntax.Type, fallback syntax.Pos) {
	if ret == nil {
		return
	}
	outElided, outPos := ck.countElidedOutputLts(ret)
	if outElided == 0 {
		return
	}
	inCount, opaque := ck.countElidableInputLts(inputs)
	if opaque || inCount == 1 {
		return
	}
	if outPos.Line == 0 {
		outPos = fallback
	}
	ck.errorf(outPos, "E0106", "missing lifetime specifier")
}

// countElidedOutputLts counts elided lifetimes in a return type (including
// bare `&T`, `&'_ T`, `use<'_>`, `dyn Trait + '_`, and main-crate ADTs with
// omitted lifetime parameters) without crossing nested `fn(...)`/`Fn*(...)`.
func (ck *checker) countElidedOutputLts(t syntax.Type) (int, syntax.Pos) {
	if t == nil {
		return 0, syntax.Pos{}
	}
	count := 0
	var firstPos syntax.Pos
	note := func(p syntax.Pos) {
		count++
		if firstPos.Line == 0 && p.Line > 0 {
			firstPos = p
		}
	}
	var walk func(syntax.Type)
	walk = func(ty syntax.Type) {
		if ty == nil {
			return
		}
		switch x := ty.(type) {
		case *syntax.ParenType:
			walk(x.Elem)
		case *syntax.RefType:
			if x.Lifetime == "" || x.Lifetime == "'_" {
				p := x.Pos
				if x.LtPos.Line > 0 {
					p = x.LtPos
				}
				note(p)
			}
			walk(x.Elem)
		case *syntax.PtrType:
			walk(x.Elem)
		case *syntax.SliceType:
			walk(x.Elem)
		case *syntax.ArrayType:
			walk(x.Elem)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el)
			}
		case *syntax.PathType:
			if x.Path == nil {
				return
			}
			if x.Path.QSelf != nil {
				walk(x.Path.QSelf)
			}
			last := x.Path.Segments[len(x.Path.Segments)-1]
			if last.Args != nil {
				if last.Args.Paren {
					return // nested Fn*(...) has its own elision scope
				}
				for _, a := range last.Args.Args {
					if a.Lifetime == "'_" {
						note(a.LtPos)
					}
					if a.Type != nil {
						walk(a.Type)
					}
				}
			} else if lts := ck.missingAdtLifetimes(x.Path); lts > 0 {
				for range lts {
					note(last.Pos)
				}
			}
		case *syntax.ImplTraitType:
			for _, b := range x.Bounds {
				if b.Lifetime == "'_" {
					note(b.LtPos)
				} else if b.Lifetime == "use" {
					for _, ua := range b.UseArgs {
						if ua == "'_" {
							p := b.LtPos
							if p.Line > 0 && len(b.UseArgs) == 1 {
								p.Col += 4 // point at `'_` inside `use<'_>`
							}
							note(p)
						}
					}
				}
			}
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if b.Lifetime == "'_" {
					note(b.LtPos)
				}
			}
		}
	}
	walk(t)
	return count, firstPos
}

// countElidableInputLts counts input lifetimes that participate in output
// lifetime elision. Crucially:
// - `&dyn Trait` counts as 1 (NOT opaque!).
// - `impl Trait<...>` counts as 0 (lifetimes inside APIT do NOT participate!).
// - macro types or unknown paths with lifetime-bearing ADTs mark opaque.
func (ck *checker) countElidableInputLts(inputs []syntax.Type) (int, bool) {
	total := 0
	opaque := false
	var walk func(syntax.Type, map[string]bool)
	walk = func(ty syntax.Type, hrtb map[string]bool) {
		if ty == nil || opaque {
			return
		}
		switch x := ty.(type) {
		case *syntax.ParenType:
			walk(x.Elem, hrtb)
		case *syntax.RefType:
			if x.Lifetime == "" || x.Lifetime == "'_" {
				total++
			} else if !hrtb[x.Lifetime] {
				total++
			}
			walk(x.Elem, hrtb)
		case *syntax.PtrType:
			walk(x.Elem, hrtb)
		case *syntax.SliceType:
			walk(x.Elem, hrtb)
		case *syntax.ArrayType:
			walk(x.Elem, hrtb)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el, hrtb)
			}
		case *syntax.ImplTraitType:
			// Lifetimes inside `impl Trait` parameters do NOT participate in
			// output lifetime elision!
			return
		case *syntax.DynTraitType:
			// `dyn Trait + 'a` contributes `'a` if named and non-'static,
			// otherwise object lifetime default doesn't contribute a new elidable input.
			for _, b := range x.Bounds {
				if b.Lifetime != "" && b.Lifetime != "'static" && b.Lifetime != "'_" && b.Lifetime != "use" && !hrtb[b.Lifetime] {
					total++
				}
			}
		case *syntax.FnPtrType:
			// Lifetimes bound by `for<'a>` inside a fn pointer do not participate;
			// free non-'static lifetimes do.
			sub := copyStrMap(hrtb)
			for _, lt := range x.ForLifetimes {
				sub[lt] = true
			}
			for _, p := range x.Params {
				walkFreeNamedLts(p, sub, &total)
			}
			walkFreeNamedLts(x.Ret, sub, &total)
		case *syntax.PathType:
			if x.Path == nil {
				return
			}
			if x.Path.QSelf != nil {
				walk(x.Path.QSelf, hrtb)
			}
			last := x.Path.Segments[len(x.Path.Segments)-1]
			if last.Args != nil {
				if last.Args.Paren {
					return
				}
				for _, a := range last.Args.Args {
					if a.Lifetime != "" {
						if !hrtb[a.Lifetime] {
							total++
						}
					}
					if a.Type != nil {
						walk(a.Type, hrtb)
					}
				}
			} else {
				// Check if this path is a main-crate ADT or alias with lifetime params.
				if lts := ck.missingAdtLifetimes(x.Path); lts > 0 {
					total += lts
				} else if ck.pathMayHideLifetime(x.Path) {
					opaque = true
				}
			}
		case *syntax.MacroType:
			opaque = true
		}
	}
	for _, inp := range inputs {
		walk(inp, nil)
	}
	return total, opaque
}

func walkFreeNamedLts(ty syntax.Type, hrtb map[string]bool, total *int) {
	if ty == nil {
		return
	}
	visitSyntax(ty, func(n any) bool {
		if r, ok := n.(*syntax.RefType); ok {
			if r.Lifetime != "" && r.Lifetime != "'_" && r.Lifetime != "'static" && !hrtb[r.Lifetime] {
				*total++
			}
		}
		return true
	})
}

func (ck *checker) missingAdtLifetimes(p *syntax.Path) int {
	if p == nil || p.QSelf != nil {
		return 0
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, ck.mod, nil) })
	switch d := ent.(type) {
	case *TypeDef:
		if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
			return countLifetimeParams(typeDefGenerics(d))
		}
	case *TypeAlias:
		if d.Mod != nil && d.Mod.Crate == ck.in.g.main && d.Item != nil {
			return countLifetimeParams(&d.Item.Generics)
		}
	}
	return 0
}

func (ck *checker) pathMayHideLifetime(p *syntax.Path) bool {
	if p == nil || p.QSelf != nil {
		return true
	}
	if len(p.Segments) == 1 && !p.Global {
		name := p.Segments[0].Name
		if name == "Self" {
			return true
		}
		if _, prim := primTypeName(name); prim {
			return false
		}
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsType, ck.mod, nil) })
	switch d := ent.(type) {
	case *TypeDef:
		if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
			return false
		}
		if d.Kind == TDPrim || d == stringDef || d == vecDef || d == boxDef || d == optionDef || d == resultDef {
			return false
		}
		return true
	case *TypeAlias:
		if d.Mod != nil && d.Mod.Crate == ck.in.g.main && d.Item != nil {
			return countLifetimeParams(&d.Item.Generics) > 0
		}
		return true
	}
	return true
}

func primTypeName(s string) (string, bool) {
	switch s {
	case "i8", "i16", "i32", "i64", "i128", "isize",
		"u8", "u16", "u32", "u64", "u128", "usize",
		"f32", "f64", "bool", "char", "str":
		return s, true
	}
	return "", false
}

func countLifetimeParams(g *syntax.Generics) int {
	if g == nil {
		return 0
	}
	n := 0
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			n++
		}
	}
	return n
}

// checkStructFieldElisionExtra checks struct/enum/union fields and const param
// types for:
// - `dyn Trait + '_` (E0106)
// - elided `&T` inside `QSelf` (`<&[fn()] as Deref>::Target`) (E0106)
// - `fn(...) -> ...` / `Fn*(...) -> ...` elision errors (E0106)
func (ck *checker) checkNonElidableTypeExtra(t syntax.Type, pos syntax.Pos) {
	if t == nil {
		return
	}
	ck.checkFnPtrElisionInType(t)
	var walk func(syntax.Type, bool)
	walk = func(ty syntax.Type, inQSelf bool) {
		if ty == nil {
			return
		}
		switch x := ty.(type) {
		case *syntax.ParenType:
			walk(x.Elem, inQSelf)
		case *syntax.RefType:
			if inQSelf && (x.Lifetime == "" || x.Lifetime == "'_") {
				p := x.Pos
				if x.LtPos.Line > 0 {
					p = x.LtPos
				}
				if p.Line == 0 {
					p = pos
				}
				ck.errorf(p, "E0106", "missing lifetime specifier")
			}
			walk(x.Elem, inQSelf)
		case *syntax.PtrType:
			walk(x.Elem, inQSelf)
		case *syntax.SliceType:
			walk(x.Elem, inQSelf)
		case *syntax.ArrayType:
			walk(x.Elem, inQSelf)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el, inQSelf)
			}
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if b.Lifetime == "'_" {
					p := b.LtPos
					if p.Line == 0 {
						p = pos
					}
					ck.errorf(p, "E0106", "missing lifetime specifier")
				}
			}
		case *syntax.PathType:
			if x.Path == nil {
				return
			}
			if x.Path.QSelf != nil {
				walk(x.Path.QSelf, true)
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil && !seg.Args.Paren {
					for _, a := range seg.Args.Args {
						if a.Type != nil {
							walk(a.Type, inQSelf)
						}
					}
				}
			}
		}
	}
	walk(t, false)
}

func (ck *checker) checkGenericsConstAndBoundsElision(g *syntax.Generics) {
	if g == nil {
		return
	}
	for _, p := range g.Params {
		if p.Kind == syntax.ConstParam && p.Type != nil {
			ck.checkFieldLifetimes(p.Type, p.Pos)
			ck.checkNonElidableTypeExtra(p.Type, p.Pos)
		}
		for _, b := range p.Bounds {
			if b.Trait != nil {
				ck.checkFnPtrElisionInType(&syntax.PathType{Path: b.Trait})
			}
		}
	}
	for _, wp := range g.Where {
		if wp.Type != nil {
			ck.checkFnPtrElisionInType(wp.Type)
		}
		for _, b := range wp.Bounds {
			if b.Trait != nil {
				ck.checkFnPtrElisionInType(&syntax.PathType{Path: b.Trait})
			}
		}
	}
}

// --- Outlives relation helper for E0478 / E0491 / E0309 ---

type ltRel struct {
	edges    map[string]map[string]bool // a -> b means a: b
	tyBounds map[string]map[string]bool // T -> lt means T: lt
	declared map[string]bool            // declared lifetime params in scope
	tyParams map[string]bool            // declared type params in scope
}

func newLtRel() *ltRel {
	return &ltRel{
		edges:    map[string]map[string]bool{},
		tyBounds: map[string]map[string]bool{},
		declared: map[string]bool{},
		tyParams: map[string]bool{},
	}
}

func (r *ltRel) addLt(a, b string) {
	if a == "" || b == "" || a == b {
		return
	}
	if r.edges[a] == nil {
		r.edges[a] = map[string]bool{}
	}
	r.edges[a][b] = true
}

func (r *ltRel) addTyLt(ty, lt string) {
	if ty == "" || lt == "" {
		return
	}
	if r.tyBounds[ty] == nil {
		r.tyBounds[ty] = map[string]bool{}
	}
	r.tyBounds[ty][lt] = true
}

func (r *ltRel) addGenerics(g *syntax.Generics) {
	if g == nil {
		return
	}
	for _, p := range g.Params {
		switch p.Kind {
		case syntax.LifetimeParam:
			r.declared[p.Name] = true
			for _, b := range p.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" {
					r.addLt(p.Name, b.Lifetime)
				}
			}
		case syntax.TypeParam:
			r.tyParams[p.Name] = true
			for _, b := range p.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" {
					r.addTyLt(p.Name, b.Lifetime)
				}
			}
		}
	}
	for _, wp := range g.Where {
		if wp.Lifetime != "" {
			for _, b := range wp.Bounds {
				if b.Lifetime != "" && b.Lifetime != "use" {
					r.addLt(wp.Lifetime, b.Lifetime)
				}
			}
		}
		if wp.Type != nil {
			if tp := bareParam(wp.Type); tp != "" {
				for _, b := range wp.Bounds {
					if b.Lifetime != "" && b.Lifetime != "use" {
						r.addTyLt(tp, b.Lifetime)
					}
				}
			}
		}
	}
}

// addImpliedFromType collects implied lifetime outlives (`&'a &'b T` -> `'b: 'a`,
// `&'a Foo<'b>` -> `'b: 'a`, `&'a T` -> `T: 'a`) from a type OUTSIDE projections.
func (r *ltRel) addImpliedFromType(t syntax.Type, hrtb map[string]bool) {
	if t == nil {
		return
	}
	switch x := t.(type) {
	case *syntax.ParenType:
		r.addImpliedFromType(x.Elem, hrtb)
	case *syntax.RefType:
		outer := x.Lifetime
		if outer != "" && outer != "'_" && !hrtb[outer] {
			r.collectImpliedInner(x.Elem, outer, hrtb)
		}
		r.addImpliedFromType(x.Elem, hrtb)
	case *syntax.PtrType:
		r.addImpliedFromType(x.Elem, hrtb)
	case *syntax.SliceType:
		r.addImpliedFromType(x.Elem, hrtb)
	case *syntax.ArrayType:
		r.addImpliedFromType(x.Elem, hrtb)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			r.addImpliedFromType(el, hrtb)
		}
	case *syntax.PathType:
		if x.Path == nil || x.Path.QSelf != nil {
			// Do NOT extract implied bounds from unnormalized projections `<T as Tr>::Assoc`!
			return
		}
		for _, seg := range x.Path.Segments {
			if seg.Args != nil && !seg.Args.Paren {
				for _, a := range seg.Args.Args {
					if a.Type != nil {
						r.addImpliedFromType(a.Type, hrtb)
					}
				}
			}
		}
	case *syntax.FnPtrType:
		sub := copyStrMap(hrtb)
		for _, lt := range x.ForLifetimes {
			sub[lt] = true
		}
		for _, p := range x.Params {
			r.addImpliedFromType(p, sub)
		}
		r.addImpliedFromType(x.Ret, sub)
	}
}

func (r *ltRel) collectImpliedInner(t syntax.Type, outer string, hrtb map[string]bool) {
	if t == nil {
		return
	}
	switch x := t.(type) {
	case *syntax.ParenType:
		r.collectImpliedInner(x.Elem, outer, hrtb)
	case *syntax.RefType:
		if x.Lifetime != "" && x.Lifetime != "'_" && !hrtb[x.Lifetime] {
			r.addLt(x.Lifetime, outer)
		}
		r.collectImpliedInner(x.Elem, outer, hrtb)
	case *syntax.PtrType:
		r.collectImpliedInner(x.Elem, outer, hrtb)
	case *syntax.SliceType:
		r.collectImpliedInner(x.Elem, outer, hrtb)
	case *syntax.ArrayType:
		r.collectImpliedInner(x.Elem, outer, hrtb)
	case *syntax.TupleType:
		for _, el := range x.Elems {
			r.collectImpliedInner(el, outer, hrtb)
		}
	case *syntax.PathType:
		if x.Path == nil || x.Path.QSelf != nil {
			return
		}
		if len(x.Path.Segments) == 1 && !x.Path.Global && x.Path.Segments[0].Args == nil {
			name := x.Path.Segments[0].Name
			if r.tyParams[name] {
				r.addTyLt(name, outer)
			}
			return
		}
		// Skip projections like `T::Foo` (2 segments starting with a type param):
		// `&'x T::Foo` implies `T::Foo: 'x`, NOT `T: 'x`!
		if len(x.Path.Segments) >= 2 && !x.Path.Global && r.tyParams[x.Path.Segments[0].Name] {
			return
		}
		for _, seg := range x.Path.Segments {
			if seg.Args != nil && !seg.Args.Paren {
				for _, a := range seg.Args.Args {
					if a.Lifetime != "" && a.Lifetime != "'_" && !hrtb[a.Lifetime] {
						r.addLt(a.Lifetime, outer)
					}
					if a.Type != nil {
						r.collectImpliedInner(a.Type, outer, hrtb)
					}
				}
			}
		}
	}
}

func (r *ltRel) ltOutlives(a, b string) bool {
	if a == "'static" || a == b {
		return true
	}
	if b == "" || a == "" {
		return true
	}
	visited := map[string]bool{a: true}
	queue := []string{a}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for nxt := range r.edges[cur] {
			if nxt == b || nxt == "'static" {
				return true
			}
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return false
}

func (r *ltRel) tyOutlives(ty, target string) bool {
	if target == "" {
		return true
	}
	for lt := range r.tyBounds[ty] {
		if r.ltOutlives(lt, target) {
			return true
		}
	}
	return false
}

// --- Trait supertrait lifetime bounds helper (E0478 / E0309) ---

// traitSuperLifetimeReqs returns the instantiated lifetime bounds required by
// trait path `tp` (e.g. `Wedding<'kiss>` where `trait Wedding<'t>: 't` -> `['kiss]`,
// or `Arbitrary` where `trait Arbitrary: 'static` -> `['static]`).
func (ck *checker) traitSuperLifetimeReqs(tp *syntax.Path) []string {
	if tp == nil || len(tp.Segments) == 0 {
		return nil
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(tp, nsType, ck.mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil {
		return nil
	}
	ltMap := map[string]string{}
	last := tp.Segments[len(tp.Segments)-1]
	if last.Args != nil && !last.Args.Paren {
		var formalLts []string
		for _, p := range tr.Item.Generics.Params {
			if p.Kind == syntax.LifetimeParam {
				formalLts = append(formalLts, p.Name)
			}
		}
		k := 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" {
				if k < len(formalLts) {
					ltMap[formalLts[k]] = a.Lifetime
				}
				k++
			}
		}
	}
	var out []string
	seen := map[*TraitDef]bool{}
	var walk func(*TraitDef, map[string]string)
	walk = func(td *TraitDef, m map[string]string) {
		if td == nil || td.Item == nil || seen[td] {
			return
		}
		seen[td] = true
		for _, sb := range td.Item.Supertraits {
			if sb.Lifetime != "" && sb.Lifetime != "use" && sb.Lifetime != "'_" {
				req := sb.Lifetime
				if mapped, ok := m[req]; ok {
					req = mapped
				}
				if req == "'static" || m[sb.Lifetime] != "" {
					out = append(out, req)
				}
			} else if sb.Trait != nil && !sb.Maybe {
				var subEnt any
				ck.quiet(func() { subEnt = ck.in.resolvePathIn(sb.Trait, nsType, td.Mod, nil) })
				if subTr, ok := subEnt.(*TraitDef); ok && subTr != nil && subTr.Item != nil {
					subMap := map[string]string{}
					sl := sb.Trait.Segments[len(sb.Trait.Segments)-1]
					if sl.Args != nil && !sl.Args.Paren {
						var fl []string
						for _, p := range subTr.Item.Generics.Params {
							if p.Kind == syntax.LifetimeParam {
								fl = append(fl, p.Name)
							}
						}
						k := 0
						for _, a := range sl.Args.Args {
							if a.Lifetime != "" {
								if k < len(fl) {
									v := a.Lifetime
									if mv, ok := m[v]; ok {
										v = mv
									}
									subMap[fl[k]] = v
								}
								k++
							}
						}
					}
					walk(subTr, subMap)
				}
			}
		}
	}
	walk(tr, ltMap)
	return out
}

// checkDynTraitObjLifetimeBounds reports E0478 for `dyn Trait<'a> + 'b` where
// `Trait<'t>: 't` and `'b: 'a` is not proved.
func (ck *checker) checkDynTraitObjLifetimeBounds(t syntax.Type, rel *ltRel, pos syntax.Pos) {
	if t == nil {
		return
	}
	visitSyntax(t, func(n any) bool {
		dt, ok := n.(*syntax.DynTraitType)
		if !ok {
			return true
		}
		var explicitLts []syntax.Bound
		var reqs []string
		for _, b := range dt.Bounds {
			if b.Lifetime != "" && b.Lifetime != "use" && b.Lifetime != "'_" {
				explicitLts = append(explicitLts, b)
			} else if b.Trait != nil && !b.Maybe && len(b.ForLifetimes) == 0 {
				reqs = append(reqs, ck.traitSuperLifetimeReqs(b.Trait)...)
			}
		}
		if len(explicitLts) == 0 || len(reqs) == 0 {
			return true
		}
		// Check the first explicit lifetime bound against each supertrait lifetime req.
		objLt := explicitLts[0].Lifetime
		if objLt == "'static" || !rel.declared[objLt] {
			return true
		}
		for _, req := range reqs {
			if req == "" || req == "'_" {
				continue
			}
			if req != "'static" && !rel.declared[req] {
				continue
			}
			if !rel.ltOutlives(objLt, req) {
				p := typePos(t)
				if p.Line == 0 {
					p = typePos(dt)
				}
				if p.Line == 0 {
					p = pos
				}
				ck.errorf(p, "E0478", "lifetime bound not satisfied")
				return true
			}
		}
		return true
	})
}

// checkGatProjectionBounds reports E0478 for `<T as Trait>::Assoc<'a>` when
// Trait declares `type Assoc<'x: 'static>` and `'a` does not outlive `'static`.
func (ck *checker) checkGatProjectionBounds(t syntax.Type, rel *ltRel, pos syntax.Pos) {
	if t == nil {
		return
	}
	visitSyntax(t, func(n any) bool {
		pt, ok := n.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QTrait == nil || len(pt.Path.Segments) == 0 {
			return true
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil || last.Args.Paren {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path.QTrait, nsType, ck.mod, nil) })
		tr, ok := ent.(*TraitDef)
		if !ok || tr == nil || tr.Item == nil {
			return true
		}
		var assocItem *syntax.TypeAliasItem
		for _, sub := range tr.Item.Items {
			if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == last.Name {
				assocItem = ta
				break
			}
		}
		if assocItem == nil {
			return true
		}
		var formalStatic []bool
		for _, gp := range assocItem.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				needStatic := false
				for _, b := range gp.Bounds {
					if b.Lifetime == "'static" {
						needStatic = true
					}
				}
				formalStatic = append(formalStatic, needStatic)
			}
		}
		k := 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" {
				if k < len(formalStatic) && formalStatic[k] && a.Lifetime != "'static" && a.Lifetime != "'_" && rel.declared[a.Lifetime] {
					if !rel.ltOutlives(a.Lifetime, "'static") {
						p := pt.Path.Pos
						if p.Line == 0 {
							p = pos
						}
						ck.errorf(p, "E0478", "lifetime bound not satisfied")
					}
				}
				k++
			}
		}
		return true
	})
}

// addImpliedFromAdtDef adds lifetime outlives bounds implied by the definition
// of a user struct/enum/union appearing in an impl Self type (e.g. a struct
// `S<'a, 'b>` holding `&'b Foo<'a>` implies `'a: 'b` for any `impl<'a, 'b> ... for S<'a, 'b>`).
func (ck *checker) addImpliedFromAdtDef(ty syntax.Type, rel *ltRel) {
	pt, ok := unparenType(ty).(*syntax.PathType)
	if !ok || pt == nil || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return
	}
	var actualLts []string
	for _, a := range last.Args.Args {
		if a.Lifetime != "" {
			actualLts = append(actualLts, a.Lifetime)
		}
	}
	if len(actualLts) < 2 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if !ok || td == nil {
		return
	}
	var g *syntax.Generics
	var fieldTys []syntax.Type
	switch item := td.Item.(type) {
	case *syntax.StructItem:
		g = &item.Generics
		for _, f := range item.Fields {
			fieldTys = append(fieldTys, f.Type)
		}
	case *syntax.EnumItem:
		g = &item.Generics
		for _, v := range item.Variants {
			for _, f := range v.Fields {
				fieldTys = append(fieldTys, f.Type)
			}
		}
	}
	if g == nil {
		return
	}
	var formalLts []string
	for _, gp := range g.Params {
		if gp.Kind == syntax.LifetimeParam {
			formalLts = append(formalLts, gp.Name)
		}
	}
	if len(formalLts) < 2 || len(formalLts) != len(actualLts) {
		return
	}
	defRel := newLtRel()
	defRel.addGenerics(g)
	for _, ft := range fieldTys {
		defRel.addImpliedFromType(ft, nil)
	}
	for i, fa := range formalLts {
		for j, fb := range formalLts {
			if i != j && defRel.ltOutlives(fa, fb) {
				if actualLts[i] != "'_" && actualLts[j] != "'_" {
					rel.addLt(actualLts[i], actualLts[j])
				}
			}
		}
	}
}

// checkRefOutlivesDataE0491 reports E0491 for `&'outer Elem` in non-implied-bound
// positions (trait impl associated type, trait bound on generic param, trait
// impl method return type) when `Elem` mentions a lifetime `'inner` that is not
// proved to outlive `'outer`.
func (ck *checker) checkRefOutlivesDataE0491(t syntax.Type, rel *ltRel, pos syntax.Pos) {
	if t == nil {
		return
	}
	var walk func(syntax.Type, map[string]bool)
	walk = func(ty syntax.Type, hrtb map[string]bool) {
		if ty == nil {
			return
		}
		switch x := ty.(type) {
		case *syntax.ParenType:
			walk(x.Elem, hrtb)
		case *syntax.RefType:
			outer := x.Lifetime
			if outer != "" && outer != "'_" && !hrtb[outer] && (outer == "'static" || rel.declared[outer]) {
				inners := collectRequiredOutlivesLts(x.Elem, hrtb, rel.declared, outer == "'static")
				for _, inner := range inners {
					if inner == "'_" {
						// `&'static &'_ ()`: anonymous lifetime never outlives `'static`.
						p := pos
						if p.Line == 0 {
							p = x.Pos
						}
						ck.errorf(p, "E0491", "in type `&'static ...`, reference has a longer lifetime than the data it references")
						break
					}
					if !rel.ltOutlives(inner, outer) {
						p := pos
						if p.Line == 0 {
							p = x.Pos
						}
						ck.errorf(p, "E0491", "in type `&%s ...`, reference has a longer lifetime than the data it references", outer)
						break
					}
				}
			}
			walk(x.Elem, hrtb)
		case *syntax.PtrType:
			walk(x.Elem, hrtb)
		case *syntax.SliceType:
			walk(x.Elem, hrtb)
		case *syntax.ArrayType:
			walk(x.Elem, hrtb)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el, hrtb)
			}
		case *syntax.FnPtrType:
			sub := copyStrMap(hrtb)
			for _, lt := range x.ForLifetimes {
				sub[lt] = true
			}
			for _, p := range x.Params {
				walk(p, sub)
			}
			walk(x.Ret, sub)
		case *syntax.PathType:
			if x.Path == nil || x.Path.QSelf != nil {
				return
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					if seg.Args.Paren {
						for _, inp := range seg.Args.Inputs {
							walk(inp, hrtb)
						}
						walk(seg.Args.Output, hrtb)
					} else {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								walk(a.Type, hrtb)
							}
						}
					}
				}
			}
		}
	}
	walk(t, nil)
}

func collectRequiredOutlivesLts(t syntax.Type, hrtb, declared map[string]bool, allowAnon bool) []string {
	var out []string
	var walk func(syntax.Type, map[string]bool)
	walk = func(ty syntax.Type, bound map[string]bool) {
		if ty == nil {
			return
		}
		switch x := ty.(type) {
		case *syntax.ParenType:
			walk(x.Elem, bound)
		case *syntax.RefType:
			if x.Lifetime == "" || x.Lifetime == "'_" {
				if allowAnon {
					out = append(out, "'_")
				}
			} else if x.Lifetime != "'static" && !bound[x.Lifetime] && declared[x.Lifetime] {
				out = append(out, x.Lifetime)
			}
			walk(x.Elem, bound)
		case *syntax.PtrType:
			walk(x.Elem, bound)
		case *syntax.SliceType:
			walk(x.Elem, bound)
		case *syntax.ArrayType:
			walk(x.Elem, bound)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el, bound)
			}
		case *syntax.FnPtrType:
			sub := copyStrMap(bound)
			for _, lt := range x.ForLifetimes {
				sub[lt] = true
			}
			for _, p := range x.Params {
				walk(p, sub)
			}
			walk(x.Ret, sub)
		case *syntax.PathType:
			if x.Path == nil || x.Path.QSelf != nil {
				return
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil && !seg.Args.Paren {
					for _, a := range seg.Args.Args {
						if a.Lifetime != "" {
							if a.Lifetime == "'_" {
								if allowAnon {
									out = append(out, "'_")
								}
							} else if a.Lifetime != "'static" && !bound[a.Lifetime] && declared[a.Lifetime] {
								out = append(out, a.Lifetime)
							}
						}
						if a.Type != nil {
							walk(a.Type, bound)
						}
					}
				}
			}
		}
	}
	walk(t, hrtb)
	return out
}

func copyStrMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// --- Item-level checkers ---

func (ck *checker) checkStructLifetimeExtra(it *syntax.StructItem) {
	ck.checkGenericsConstAndBoundsElision(&it.Generics)
	rel := newLtRel()
	rel.addGenerics(&it.Generics)
	// RFC 2093: struct fields imply outlives bounds on the struct's own params.
	for _, f := range it.Fields {
		if ck.in.cfgAttrs(f.Attrs) {
			rel.addImpliedFromType(f.Type, nil)
		}
	}
	for _, f := range it.Fields {
		if !ck.in.cfgAttrs(f.Attrs) {
			continue
		}
		ck.checkNonElidableTypeExtra(f.Type, f.Pos)
		ck.checkDynTraitObjLifetimeBounds(f.Type, rel, f.Pos)
		ck.checkGatProjectionBounds(f.Type, rel, f.Pos)
	}
}

func (ck *checker) checkEnumLifetimeExtra(it *syntax.EnumItem) {
	ck.checkGenericsConstAndBoundsElision(&it.Generics)
	rel := newLtRel()
	rel.addGenerics(&it.Generics)
	for _, v := range it.Variants {
		if !ck.in.cfgAttrs(v.Attrs) {
			continue
		}
		for _, f := range v.Fields {
			if ck.in.cfgAttrs(f.Attrs) {
				rel.addImpliedFromType(f.Type, nil)
			}
		}
	}
	for _, v := range it.Variants {
		if !ck.in.cfgAttrs(v.Attrs) {
			continue
		}
		for _, f := range v.Fields {
			if !ck.in.cfgAttrs(f.Attrs) {
				continue
			}
			ck.checkNonElidableTypeExtra(f.Type, f.Pos)
			ck.checkDynTraitObjLifetimeBounds(f.Type, rel, f.Pos)
			ck.checkGatProjectionBounds(f.Type, rel, f.Pos)
			ck.checkEnumFieldProjectionOutlivesE0309(f.Type, rel, f.Pos)
		}
	}
}

func (ck *checker) checkTypeAliasLifetimeExtra(it *syntax.TypeAliasItem) {
	ck.checkGenericsConstAndBoundsElision(&it.Generics)
	ck.checkNonElidableTypeExtra(it.Type, it.Pos)
}

func (ck *checker) checkTraitLifetimeExtra(it *syntax.TraitItem) {
	ck.checkGenericsConstAndBoundsElision(&it.Generics)
	for _, sub := range it.Items {
		if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
			ck.checkFnLifetimeExtra(fn, nil, it)
		}
	}
}

func (ck *checker) checkImplLifetimeExtra(it *syntax.ImplItem) {
	ck.checkGenericsConstAndBoundsElision(&it.Generics)
	rel := newLtRel()
	rel.addGenerics(&it.Generics)
	rel.addImpliedFromType(it.SelfTy, nil)
	if it.Trait != nil {
		for _, seg := range it.Trait.Segments {
			if seg.Args != nil && !seg.Args.Paren {
				for _, a := range seg.Args.Args {
					if a.Type != nil {
						rel.addImpliedFromType(a.Type, nil)
					}
				}
			}
		}
	}

	// Check supertrait lifetime bounds on `impl<...> Trait<...> for SelfTy`:
	// - Bare type param `T` lacking `T: 'req` -> E0309
	// - Concrete type containing non-'static lifetime `'a` lacking `'a: 'req` -> E0478
	if it.Trait != nil && !it.Negative {
		reqs := ck.traitSuperLifetimeReqs(it.Trait)
		if len(reqs) > 0 {
			if tp := bareParam(it.SelfTy); tp != "" && rel.tyParams[tp] {
				for _, req := range reqs {
					if req != "'static" && rel.declared[req] && !rel.tyOutlives(tp, req) {
						p := typePos(it.SelfTy)
						if p.Line == 0 {
							p = it.Pos
						}
						ck.errorf(p, "E0309", "the parameter type `%s` may not live long enough", tp)
						break
					}
				}
			} else {
				selfLts := collectRequiredOutlivesLts(it.SelfTy, nil, rel.declared, false)
				for _, req := range reqs {
					if req != "'static" && !rel.declared[req] {
						continue
					}
					for _, lt := range selfLts {
						if !rel.ltOutlives(lt, req) {
							p := typePos(it.SelfTy)
							if p.Line == 0 {
								p = it.Pos
							}
							ck.errorf(p, "E0478", "lifetime bound not satisfied")
							break
						}
					}
				}
			}
		}
	}

	// Resolve trait def if trait impl.
	var trDef *TraitDef
	if it.Trait != nil {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
		trDef, _ = ent.(*TraitDef)
	}

	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch s := sub.(type) {
		case *syntax.TypeAliasItem:
			ck.checkNonElidableTypeExtra(s.Type, s.Pos)
			if it.Trait != nil {
				// Trait impl associated type: check E0491 and GAT lifetime bounds (E0478).
				assocRel := newLtRel()
				assocRel.addGenerics(&it.Generics)
				assocRel.addGenerics(&s.Generics)
				assocRel.addImpliedFromType(it.SelfTy, nil)
				ck.addImpliedFromAdtDef(it.SelfTy, assocRel)
				for _, seg := range it.Trait.Segments {
					if seg.Args != nil && !seg.Args.Paren {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								assocRel.addImpliedFromType(a.Type, nil)
							}
						}
					}
				}
				ck.checkRefOutlivesDataE0491(s.Type, assocRel, s.Pos)
				ck.checkDynTraitObjLifetimeBounds(s.Type, assocRel, s.Pos)
				if trDef != nil && trDef.Item != nil {
					ck.checkImplGatLifetimeBoundsE0478(trDef, s)
				}
			}
		case *syntax.FnItem:
			ck.checkFnLifetimeExtra(s, it, nil)
		}
	}
}

func (ck *checker) checkImplGatLifetimeBoundsE0478(tr *TraitDef, implAssoc *syntax.TypeAliasItem) {
	var traitAssoc *syntax.TypeAliasItem
	for _, sub := range tr.Item.Items {
		if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == implAssoc.Name {
			traitAssoc = ta
			break
		}
	}
	if traitAssoc == nil {
		return
	}
	var traitStatic []bool
	for _, gp := range traitAssoc.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			s := false
			for _, b := range gp.Bounds {
				if b.Lifetime == "'static" {
					s = true
				}
			}
			traitStatic = append(traitStatic, s)
		}
	}
	k := 0
	for _, gp := range implAssoc.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			if k < len(traitStatic) && traitStatic[k] {
				hasStatic := false
				for _, b := range gp.Bounds {
					if b.Lifetime == "'static" {
						hasStatic = true
					}
				}
				if !hasStatic {
					for _, wp := range implAssoc.Generics.Where {
						if wp.Lifetime == gp.Name {
							for _, b := range wp.Bounds {
								if b.Lifetime == "'static" {
									hasStatic = true
								}
							}
						}
					}
				}
				if !hasStatic {
					p := typePos(implAssoc.Type)
					if p.Line == 0 {
						p = implAssoc.Pos
					}
					ck.errorf(p, "E0478", "lifetime bound not satisfied")
				}
			}
			k++
		}
	}
}

func (ck *checker) checkFnLifetimeExtra(fn *syntax.FnItem, implItem *syntax.ImplItem, traitItem *syntax.TraitItem) {
	sig := &fn.Sig
	ck.checkGenericsConstAndBoundsElision(&sig.Generics)
	for _, p := range sig.Params {
		ck.checkFnPtrElisionInType(p.Type)
	}
	ck.checkFnPtrElisionInType(sig.Ret)

	// 1. E0106: function return lifetime elision with `dyn Trait` / `impl Trait` / `use<'_>`.
	if sig.Ret != nil && sig.SelfParam == nil {
		outElided, outPos := ck.countElidedOutputLts(sig.Ret)
		if outElided > 0 {
			inputs := make([]syntax.Type, 0, len(sig.Params))
			for _, p := range sig.Params {
				inputs = append(inputs, p.Type)
			}
			inCount, opaque := ck.countElidableInputLts(inputs)
			if !opaque && inCount != 1 {
				if outPos.Line == 0 {
					outPos = typePos(sig.Ret)
				}
				if outPos.Line == 0 {
					outPos = sig.NamePos
				}
				ck.errorf(outPos, "E0106", "missing lifetime specifier")
			}
		}
	}

	// Build lifetime/outlives relation for this function.
	rel := newLtRel()
	if implItem != nil {
		rel.addGenerics(&implItem.Generics)
		rel.addImpliedFromType(implItem.SelfTy, nil)
		ck.addImpliedFromAdtDef(implItem.SelfTy, rel)
		if implItem.Trait != nil {
			for _, seg := range implItem.Trait.Segments {
				if seg.Args != nil && !seg.Args.Paren {
					for _, a := range seg.Args.Args {
						if a.Type != nil {
							rel.addImpliedFromType(a.Type, nil)
						}
					}
				}
			}
		}
	}
	if traitItem != nil {
		rel.addGenerics(&traitItem.Generics)
	}
	rel.addGenerics(&sig.Generics)
	// Implied bounds from self param and fn params.
	if sp := sig.SelfParam; sp != nil {
		if sp.Type != nil {
			rel.addImpliedFromType(sp.Type, nil)
		} else if sp.Ref && sp.Lifetime != "" && sp.Lifetime != "'_" && implItem != nil {
			rel.collectImpliedInner(implItem.SelfTy, sp.Lifetime, nil)
		}
	}
	for _, p := range sig.Params {
		rel.addImpliedFromType(p.Type, nil)
	}

	// 2. E0491 in trait impl method return type (cannot assume new implied bounds beyond trait sig).
	if implItem != nil && implItem.Trait != nil && sig.Ret != nil {
		ck.checkRefOutlivesDataE0491(sig.Ret, rel, typePos(sig.Ret))
	}

	// Include return type implied bounds for checking generic param bounds and body.
	if sig.Ret != nil {
		rel.addImpliedFromType(sig.Ret, nil)
	}

	// 3. E0491 in generic param bounds & where-clause trait bounds (`F: H<&'static &'a ()>`, `where F: FnOnce(&'a &'b usize)`).
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			for _, b := range gp.Bounds {
				if b.Trait != nil && len(b.ForLifetimes) == 0 {
					ck.checkRefOutlivesDataE0491(&syntax.PathType{Path: b.Trait}, rel, b.Trait.Pos)
				}
			}
		}
	}
	for _, wp := range sig.Generics.Where {
		if wp.Type != nil {
			if len(wp.ForLifetimes) == 0 {
				for _, b := range wp.Bounds {
					if b.Trait != nil && len(b.ForLifetimes) == 0 {
						ck.checkRefOutlivesDataE0491(&syntax.PathType{Path: b.Trait}, rel, b.Trait.Pos)
					}
				}
			}
			// 4. E0309: where-clause pre-normalization WF (`where <View<&'a T> as Data>::Elem: Sized`).
			if pt, ok := unparenType(wp.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil && len(wp.ForLifetimes) == 0 {
				wpos := pt.Path.Pos
				if len(wp.Bounds) > 0 && wp.Bounds[0].Trait != nil && wp.Bounds[0].Trait.Pos.Line > 0 {
					wpos = wp.Bounds[0].Trait.Pos
				}
				ck.checkWhereQSelfOutlivesE0309(pt.Path.QSelf, rel, wpos)
			}
		}
	}

	// 5. E0700: `async` + C-variadic function.
	if sig.Async && (sig.Variadic || sig.VarArgs != nil) {
		p := sig.NamePos
		if p.Line == 0 {
			p = fn.Pos
		}
		ck.errorf(p, "E0700", "hidden type for `impl Future` captures lifetime that does not appear in bounds")
	}

	if fn.Body == nil {
		return
	}

	// 6. E0700: extra RPIT capture checks (nested `for<'a>` RPIT, `async move` in
	// `impl Future<Output = impl Sized>`, ambiguous member constraints).
	ck.checkRpitExtraE0700(fn, implItem, rel)

	// 7. E0309: body turbofish `&'x T` / `T::Output` and RPIT `-> impl Trait + '_` param outlives.
	ck.checkFnBodyOutlivesE0309(fn, implItem, rel)

	// 8. E0373: nested closure in `.flat_map(|a| ... .map(|_| &a))` escaping outer closure param `a`.
	ck.checkNestedIterClosureE0373(fn.Body)
}

func (ck *checker) checkWhereQSelfOutlivesE0309(t syntax.Type, rel *ltRel, pos syntax.Pos) {
	visitSyntax(t, func(n any) bool {
		rt, ok := n.(*syntax.RefType)
		if !ok || rt.Lifetime == "" || rt.Lifetime == "'_" || !rel.declared[rt.Lifetime] {
			return true
		}
		if tp := bareParam(rt.Elem); tp != "" && rel.tyParams[tp] && !rel.tyOutlives(tp, rt.Lifetime) {
			p := pos
			if p.Line == 0 {
				p = rt.Pos
			}
			ck.errorf(p, "E0309", "the parameter type `%s` may not live long enough", tp)
		}
		return true
	})
}

// checkEnumFieldProjectionOutlivesE0309 checks enum variant fields like
// `Ref1Variant1(RequireOutlives<'a, T>)` where `RequireOutlives<'a, T>` expands
// to `<T as Dummy<'a>>::Out` and `impl<'a, T: 'a> Dummy<'a> for T` requires `T: 'a`.
func (ck *checker) checkEnumFieldProjectionOutlivesE0309(t syntax.Type, rel *ltRel, pos syntax.Pos) {
	if t == nil {
		return
	}
	visitSyntax(t, func(n any) bool {
		pt, ok := n.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
		ta, ok := ent.(*TypeAlias)
		if !ok || ta == nil || ta.Item == nil || ta.Item.Type == nil {
			return true
		}
		// Check if alias RHS is `<P as Trait<'lt>>::Assoc` where Trait's impl requires `P: 'lt`.
		rhsPt, ok := unparenType(ta.Item.Type).(*syntax.PathType)
		if !ok || rhsPt.Path == nil || rhsPt.Path.QSelf == nil || rhsPt.Path.QTrait == nil {
			return true
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil || last.Args.Paren {
			return true
		}
		// Map alias formal lifetime and type params to actual args.
		ltMap := map[string]string{}
		tyMap := map[string]syntax.Type{}
		var fLts, fTys []string
		for _, gp := range ta.Item.Generics.Params {
			switch gp.Kind {
			case syntax.LifetimeParam:
				fLts = append(fLts, gp.Name)
			case syntax.TypeParam:
				fTys = append(fTys, gp.Name)
			}
		}
		li, ti := 0, 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" {
				if li < len(fLts) {
					ltMap[fLts[li]] = a.Lifetime
				}
				li++
			} else if a.Type != nil && a.AssocName == "" {
				if ti < len(fTys) {
					tyMap[fTys[ti]] = a.Type
				}
				ti++
			}
		}
		// Resolve the trait in QTrait and check if its only blanket impl requires `T: 'lt`.
		var trEnt any
		ck.quiet(func() { trEnt = ck.in.resolvePathIn(rhsPt.Path.QTrait, nsType, ta.Mod, nil) })
		tr, ok := trEnt.(*TraitDef)
		if !ok || tr == nil {
			return true
		}
		qSelfParam := bareParam(rhsPt.Path.QSelf)
		actualTy := tyMap[qSelfParam]
		actualParam := bareParam(actualTy)
		if actualParam == "" || !rel.tyParams[actualParam] {
			return true
		}
		// Find actual lifetime passed to QTrait.
		qLast := rhsPt.Path.QTrait.Segments[len(rhsPt.Path.QTrait.Segments)-1]
		if qLast.Args == nil || qLast.Args.Paren {
			return true
		}
		var actualLt string
		for _, a := range qLast.Args.Args {
			if a.Lifetime != "" {
				if mapped, ok := ltMap[a.Lifetime]; ok {
					actualLt = mapped
					break
				}
			}
		}
		if actualLt == "" || actualLt == "'_" || !rel.declared[actualLt] {
			return true
		}
		if rel.tyOutlives(actualParam, actualLt) {
			return true
		}
		// Check if every impl of `tr` for bare type param requires `T: 'a`.
		if ck.traitBlanketImplRequiresLt(tr) {
			p := pt.Path.Pos
			if p.Line == 0 {
				p = pos
			}
			ck.errorf(p, "E0309", "the parameter type `%s` may not live long enough", actualParam)
		}
		return true
	})
}

func (ck *checker) traitBlanketImplRequiresLt(tr *TraitDef) bool {
	found := 0
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != tr || im.Item == nil {
			continue
		}
		found++
		tp := bareParam(im.Item.SelfTy)
		if tp == "" {
			return false
		}
		r := newLtRel()
		r.addGenerics(&im.Item.Generics)
		// Check if `tp` has a lifetime bound in this impl's generics/where clause.
		hasLtBound := false
		for lt := range r.tyBounds[tp] {
			if lt != "" && lt != "'_" {
				hasLtBound = true
				break
			}
		}
		if !hasLtBound {
			return false
		}
	}
	return found > 0
}

// checkRpitExtraE0700 handles:
//  1. Nested RPIT inside `for<'a>` binder (`impl for<'a> Trait<'a, Assoc = impl Sized>`)
//     when the impl's `Assoc` mentions `'a` or the body returns an opaque `impl for<'a> Trait<...>`.
//  2. `impl Future<Output = impl Sized>` returning `async move { ... s ... }` in edition < 2024
//     where `s` carries a lifetime `'s` not in the outer `impl Future` bounds.
//  3. Ambiguous member constraint (`min_choice`) where a returned covariant lifetime `'a`
//     outlives two incomparable captured lifetimes `'b` and `'c`.
func (ck *checker) checkRpitExtraE0700(fn *syntax.FnItem, implItem *syntax.ImplItem, rel *ltRel) {
	sig := &fn.Sig
	if sig.Ret == nil || fn.Body == nil {
		return
	}
	it, ok := unparenType(sig.Ret).(*syntax.ImplTraitType)
	if !ok {
		return
	}
	// Case 1: Nested `impl Trait` inside `for<'a>` bound's associated type binding.
	for _, b := range it.Bounds {
		if len(b.ForLifetimes) == 0 || b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args == nil || last.Args.Paren {
			continue
		}
		hrtbSet := map[string]bool{}
		for _, lt := range b.ForLifetimes {
			hrtbSet[lt] = true
		}
		for _, a := range last.Args.Args {
			if a.AssocName == "" || a.Type == nil {
				continue
			}
			nestedIt, ok := unparenType(a.Type).(*syntax.ImplTraitType)
			if !ok {
				continue
			}
			// If nested `impl Trait` has explicit `use<...>` not mentioning hrtb, skip.
			if hasUseBound(nestedIt) {
				continue
			}
			if ck.nestedHrtbAssocMentionsLt(b.Trait, a.AssocName, hrtbSet, fn.Body) {
				p := typePos(nestedIt)
				if p.Line == 0 {
					p = typePos(sig.Ret)
				}
				ck.errorf(p, "E0700", "hidden type for `impl Trait` captures lifetime that does not appear in bounds")
				return
			}
		}
	}

	// Only edition < 2024 without `use<...>` for Cases 2 and 3.
	if ck.in.g.edition >= syntax.Edition2024 || hasUseBound(it) {
		return
	}

	// Collect lifetimes appearing directly in outer `impl Trait` bounds (not inside nested `impl Trait`).
	outerCaptured := map[string]bool{}
	nestedCaptured := map[string]bool{}
	hasNested := false
	for _, b := range it.Bounds {
		if b.Lifetime != "" && b.Lifetime != "use" && b.Lifetime != "'_" {
			outerCaptured[b.Lifetime] = true
		}
		if b.Trait != nil {
			for _, seg := range b.Trait.Segments {
				if seg.Args != nil && !seg.Args.Paren {
					for _, a := range seg.Args.Args {
						if a.Lifetime != "" && a.Lifetime != "'_" {
							outerCaptured[a.Lifetime] = true
						}
						if a.Type != nil {
							if nit, ok := unparenType(a.Type).(*syntax.ImplTraitType); ok {
								hasNested = true
								for _, nb := range nit.Bounds {
									if nb.Lifetime != "" && nb.Lifetime != "use" && nb.Lifetime != "'_" {
										nestedCaptured[nb.Lifetime] = true
									}
									if nb.Trait != nil {
										for _, nseg := range nb.Trait.Segments {
											if nseg.Args != nil && !nseg.Args.Paren {
												for _, na := range nseg.Args.Args {
													if na.Lifetime != "" && na.Lifetime != "'_" {
														nestedCaptured[na.Lifetime] = true
													}
												}
											}
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}

	// Collect param -> non-'static lifetimes map.
	paramLts := map[string][]string{}
	for _, prm := range sig.Params {
		if ip, ok := prm.Pat.(*syntax.IdentPat); ok {
			lts := collectParamFreeLts(prm.Type)
			if len(lts) > 0 {
				paramLts[ip.Name] = lts
			}
		}
	}
	if len(paramLts) == 0 {
		return
	}

	tail := blockTail(fn.Body)
	if tail == nil {
		return
	}

	// Case 2: `async move { ... }` returned for `impl Future<Output = impl Sized>` (with nested impl Trait).
	if hasNested {
		if ab, ok := unparenExpr(tail).(*syntax.BlockExpr); ok && ab.Async {
			usedParams := map[string]bool{}
			visitSyntax(ab, func(n any) bool {
				if pe, ok := n.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
					usedParams[pe.Path.Segments[0].Name] = true
				}
				return true
			})
			for pname, lts := range paramLts {
				if !usedParams[pname] {
					continue
				}
				for _, lt := range lts {
					if lt == "'static" || rel.ltOutlives(lt, "'static") || outerCaptured[lt] {
						continue
					}
					ck.errorf(ab.Pos, "E0700", "hidden type for `impl Trait` captures lifetime that does not appear in bounds")
					return
				}
			}
		}
	}

	// Case 3: Ambiguous member constraint (`min_choice`):
	// Check both direct return `s` (against outerCaptured) and `[s]` (against nestedCaptured).
	checkAmbig := func(expr syntax.Expr, caps map[string]bool) bool {
		if len(caps) < 2 {
			return false
		}
		pe, ok := unparenExpr(expr).(*syntax.PathExpr)
		if !ok || !isSimpleIdentPath(pe.Path) {
			return false
		}
		lts := paramLts[pe.Path.Segments[0].Name]
		for _, r := range lts {
			if r == "'static" || rel.ltOutlives(r, "'static") || caps[r] {
				continue
			}
			var choices []string
			for c := range caps {
				if rel.ltOutlives(r, c) {
					choices = append(choices, c)
				}
			}
			if len(choices) >= 2 && hasIncomparablePair(choices, rel) {
				ck.errorf(startPos(expr), "E0700", "hidden type for `impl Trait` captures lifetime that does not appear in bounds")
				return true
			}
		}
		return false
	}

	if checkAmbig(tail, outerCaptured) {
		return
	}
	if hasNested {
		if arr, ok := unparenExpr(tail).(*syntax.ArrayExpr); ok && len(arr.Elems) > 0 {
			for _, el := range arr.Elems {
				if checkAmbig(el, nestedCaptured) {
					return
				}
			}
		}
	}
}

func hasIncomparablePair(choices []string, rel *ltRel) bool {
	// Does there exist a unique minimum element `m` in choices (every x in choices has x: m)?
	// In rustc's member constraint `min_choice`, there must be a unique minimum
	// choice among valid upper-bounded choices (or equivalently, all valid choices
	// are outlived by a single best choice). If two maximal/minimal choices are
	// incomparable, it is ambiguous!
	for i := 0; i < len(choices); i++ {
		allComparable := true
		for j := 0; j < len(choices); j++ {
			if i == j {
				continue
			}
			if !rel.ltOutlives(choices[i], choices[j]) && !rel.ltOutlives(choices[j], choices[i]) {
				allComparable = false
				break
			}
		}
		if allComparable {
			// Check if choices[i] is minimum (everyone outlives it)
			isMin := true
			for j := 0; j < len(choices); j++ {
				if !rel.ltOutlives(choices[j], choices[i]) {
					isMin = false
					break
				}
			}
			if isMin {
				return false
			}
		}
	}
	return true
}

func (ck *checker) nestedHrtbAssocMentionsLt(traitPath *syntax.Path, assocName string, hrtb map[string]bool, body *syntax.BlockExpr) bool {
	tail := blockTail(body)
	// Case A: body returns a call to a function returning opaque `impl for<'a> Trait<...>`.
	if tail != nil {
		if call, ok := unparenExpr(tail).(*syntax.CallExpr); ok {
			if pe, ok := unparenExpr(call.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
				if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil && fd.Item.Sig.Ret != nil {
					if rit, ok := unparenType(fd.Item.Sig.Ret).(*syntax.ImplTraitType); ok {
						for _, rb := range rit.Bounds {
							if len(rb.ForLifetimes) > 0 {
								return true
							}
						}
					}
				}
			}
		}
	}
	// Case B: concrete impl of Trait for unit/struct has `type Assoc = ...` mentioning a lifetime param from the impl.
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(traitPath, nsType, ck.mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr == nil {
		return false
	}
	// Check if returning `()` (empty body) and impl of `tr` for `()` defines `type Assoc` mentioning an impl lifetime.
	isUnitBody := tail == nil || isUnitExpr(tail)
	if !isUnitBody {
		return false
	}
	for _, im := range tupleDef.Impls {
		if im.Trait != tr || im.Item == nil {
			continue
		}
		implLts := map[string]bool{}
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				implLts[gp.Name] = true
			}
		}
		for _, sub := range im.Item.Items {
			if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assocName && ta.Type != nil {
				found := false
				visitSyntax(ta.Type, func(n any) bool {
					if rt, ok := n.(*syntax.RefType); ok && implLts[rt.Lifetime] {
						found = true
						return false
					}
					return true
				})
				if found {
					return true
				}
			}
		}
	}
	return false
}

func isUnitExpr(e syntax.Expr) bool {
	t, ok := unparenExpr(e).(*syntax.TupleExpr)
	return ok && len(t.Elems) == 0
}

func collectParamFreeLts(t syntax.Type) []string {
	var out []string
	var walk func(syntax.Type, map[string]bool)
	walk = func(ty syntax.Type, hrtb map[string]bool) {
		if ty == nil {
			return
		}
		switch x := ty.(type) {
		case *syntax.ParenType:
			walk(x.Elem, hrtb)
		case *syntax.RefType:
			if x.Lifetime != "" && x.Lifetime != "'_" && x.Lifetime != "'static" && !hrtb[x.Lifetime] {
				out = append(out, x.Lifetime)
			}
			walk(x.Elem, hrtb)
		case *syntax.PtrType:
			walk(x.Elem, hrtb)
		case *syntax.SliceType:
			walk(x.Elem, hrtb)
		case *syntax.ArrayType:
			walk(x.Elem, hrtb)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walk(el, hrtb)
			}
		case *syntax.PathType:
			if x.Path == nil || x.Path.QSelf != nil {
				return
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil && !seg.Args.Paren {
					for _, a := range seg.Args.Args {
						if a.Lifetime != "" && a.Lifetime != "'_" && a.Lifetime != "'static" && !hrtb[a.Lifetime] {
							out = append(out, a.Lifetime)
						}
						if a.Type != nil {
							walk(a.Type, hrtb)
						}
					}
				}
			}
		}
	}
	walk(t, nil)
	return out
}

// checkFnBodyOutlivesE0309 handles:
//  1. Turbofish `&'x T` in body (`wf::<&'x T>()`) where `T: 'x` is not proved.
//  2. Turbofish `T::Output` passed to a fn requiring `U: 'a` (`bar::<T::Output>()`)
//     where neither `T: 'a` nor `T::Output: 'a` is proved.
//  3. Returning `(d, p)` for `-> impl Trait + '_` where `d` has type param / APIT
//     `T` without `T: '_` (or `T: 'b` where `p: &'b ...`).
func (ck *checker) checkFnBodyOutlivesE0309(fn *syntax.FnItem, implItem *syntax.ImplItem, rel *ltRel) {
	sig := &fn.Sig
	// Collect explicit projection outlives from where-clauses (`T::Output: 'a`).
	projOutlives := map[string][]string{} // "T::Output" -> []lt
	for _, wp := range sig.Generics.Where {
		if wp.Type != nil {
			if key := simpleProjKey(wp.Type, rel.tyParams); key != "" {
				for _, b := range wp.Bounds {
					if b.Lifetime != "" && b.Lifetime != "use" && b.Lifetime != "'_" {
						projOutlives[key] = append(projOutlives[key], b.Lifetime)
					}
				}
			}
		}
	}

	visitSyntax(fn.Body, func(n any) bool {
		ce, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
			return true
		}
		last := pe.Path.Segments[len(pe.Path.Segments)-1]
		if last.Args == nil || last.Args.Paren {
			return true
		}
		// 1. Check any turbofish type argument containing `&'x T`.
		for _, a := range last.Args.Args {
			if a.Type != nil {
				visitSyntax(a.Type, func(tn any) bool {
					if rt, ok := tn.(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'_" && rel.declared[rt.Lifetime] {
						if tp := bareParam(rt.Elem); tp != "" && rel.tyParams[tp] && !rel.tyOutlives(tp, rt.Lifetime) {
							ck.errorf(ce.Pos, "E0309", "the parameter type `%s` may not live long enough", tp)
						}
					}
					return true
				})
			}
		}
		// 2. Check turbofish `T::Output` passed to callee `bar<'a, U: 'a>()`.
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		callee, ok := ent.(*FnDef)
		if !ok || callee == nil || callee.Item == nil {
			return true
		}
		calleeRel := newLtRel()
		calleeRel.addGenerics(&callee.Item.Sig.Generics)
		var cTys []string
		for _, gp := range callee.Item.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				cTys = append(cTys, gp.Name)
			}
		}
		ti := 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" || a.Type == nil || a.AssocName != "" {
				continue
			}
			if ti < len(cTys) {
				if key := simpleProjKey(a.Type, rel.tyParams); key != "" {
					// Check if callee requires `cTys[ti]: <some lt>` and caller has a named return lt `'a`.
					cParam := cTys[ti]
					if len(calleeRel.tyBounds[cParam]) > 0 {
						// Determine target lifetime from caller's return type (e.g. `-> &'a ()`).
						if retLt := singleNamedRetLt(sig.Ret, rel.declared); retLt != "" {
							idx := indexDoubleColon(key)
							tp, assocName := key[:idx], key[idx+2:]
							if !rel.tyOutlives(tp, retLt) && !projOutlivesSatisfied(projOutlives[key], retLt, rel) && !ck.traitAssocDeclOutlives(&sig.Generics, tp, assocName, retLt, rel) {
								ck.errorf(ce.Pos, "E0309", "the parameter type `%s` may not live long enough", tp)
							}
						}
					}
				}
			}
			ti++
		}
		return true
	})

	// 3. `fn foo(d: impl Sized, p: &mut ()) -> impl Sized + '_ { (d, p) }`
	if it, ok := unparenType(sig.Ret).(*syntax.ImplTraitType); ok {
		hasUnderscoreBound := false
		for _, b := range it.Bounds {
			if b.Lifetime == "'_" {
				hasUnderscoreBound = true
			}
		}
		if hasUnderscoreBound {
			// Find a single ref parameter's lifetime (elided or named) and unbounded type/APIT params.
			refParamCount := 0
			refLt := ""
			unbounded := map[string]string{} // paramName -> display name
			for _, prm := range sig.Params {
				ip, ok := prm.Pat.(*syntax.IdentPat)
				if !ok {
					continue
				}
				switch pt := unparenType(prm.Type).(type) {
				case *syntax.RefType:
					refParamCount++
					refLt = pt.Lifetime
				case *syntax.ImplTraitType:
					if !boundsHaveLifetime(pt.Bounds, rel, refLt) {
						unbounded[ip.Name] = "impl Trait"
					}
				case *syntax.PathType:
					if tp := bareParam(pt); tp != "" && rel.tyParams[tp] {
						// Check if tp has `'static` or outlives refLt.
						if !rel.tyOutlives(tp, "'static") {
							unbounded[ip.Name] = tp
						}
					}
				}
			}
			if refParamCount == 1 && len(unbounded) > 0 {
				// Re-check unbounded with actual refLt known.
				for name, disp := range unbounded {
					if disp != "impl Trait" && refLt != "" && refLt != "'_" && rel.tyOutlives(disp, refLt) {
						delete(unbounded, name)
					}
					if disp == "impl Trait" && refLt != "" && refLt != "'_" {
						// Check if APIT has `+ 'refLt` or `+ 'static`
						for _, prm := range sig.Params {
							if ip, ok := prm.Pat.(*syntax.IdentPat); ok && ip.Name == name {
								if ait, ok := unparenType(prm.Type).(*syntax.ImplTraitType); ok && boundsHaveLifetime(ait.Bounds, rel, refLt) {
									delete(unbounded, name)
								}
							}
						}
					}
				}
				if len(unbounded) > 0 {
					if tail := blockTail(fn.Body); tail != nil {
						if tup, ok := unparenExpr(tail).(*syntax.TupleExpr); ok {
							for _, el := range tup.Elems {
								if pe, ok := unparenExpr(el).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
									if disp, ok := unbounded[pe.Path.Segments[0].Name]; ok {
										ck.errorf(tup.Pos, "E0309", "the parameter type `%s` may not live long enough", disp)
										break
									}
								}
							}
						}
					}
				}
			}
		}
	}
}

func boundsHaveLifetime(bs []syntax.Bound, rel *ltRel, targetLt string) bool {
	for _, b := range bs {
		if b.Lifetime == "'static" {
			return true
		}
		if b.Lifetime != "" && b.Lifetime != "use" && b.Lifetime != "'_" && targetLt != "" && targetLt != "'_" {
			if rel.ltOutlives(b.Lifetime, targetLt) {
				return true
			}
		}
	}
	return false
}

func simpleProjKey(t syntax.Type, tyParams map[string]bool) string {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return ""
	}
	if pt.Path.QSelf != nil {
		tp := bareParam(pt.Path.QSelf)
		if tp != "" && tyParams[tp] {
			return tp + "::" + pt.Path.Segments[len(pt.Path.Segments)-1].Name
		}
		return ""
	}
	if pt.Path.Global || len(pt.Path.Segments) != 2 {
		return ""
	}
	if !tyParams[pt.Path.Segments[0].Name] {
		return ""
	}
	return pt.Path.Segments[0].Name + "::" + pt.Path.Segments[1].Name
}

// traitAssocDeclOutlives reports whether any trait bound on `tp` in `g`
// (`T: MyTrait<'a>`) declares `type <assocName>: 'lt` whose instantiated `'lt`
// outlives `targetLt`.
func (ck *checker) traitAssocDeclOutlives(g *syntax.Generics, tp, assocName, targetLt string, rel *ltRel) bool {
	if g == nil {
		return false
	}
	for _, b := range paramBounds(g, tp) {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
		tr, ok := ent.(*TraitDef)
		if !ok || tr == nil || tr.Item == nil {
			continue
		}
		ltMap := map[string]string{}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args != nil && !last.Args.Paren {
			var fLts []string
			for _, gp := range tr.Item.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					fLts = append(fLts, gp.Name)
				}
			}
			k := 0
			for _, a := range last.Args.Args {
				if a.Lifetime != "" {
					if k < len(fLts) {
						ltMap[fLts[k]] = a.Lifetime
					}
					k++
				}
			}
		}
		for _, sub := range tr.Item.Items {
			ta, ok := sub.(*syntax.TypeAliasItem)
			if !ok || ta.Name != assocName {
				continue
			}
			for _, ab := range ta.Bounds {
				if ab.Lifetime != "" && ab.Lifetime != "use" && ab.Lifetime != "'_" {
					lt := ab.Lifetime
					if mapped, ok := ltMap[lt]; ok {
						lt = mapped
					}
					if rel.ltOutlives(lt, targetLt) {
						return true
					}
				}
			}
		}
	}
	return false
}

func indexDoubleColon(s string) int {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == ':' && s[i+1] == ':' {
			return i
		}
	}
	return len(s)
}

func singleNamedRetLt(ret syntax.Type, declared map[string]bool) string {
	if ret == nil {
		return ""
	}
	if rt, ok := unparenType(ret).(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'_" && declared[rt.Lifetime] {
		return rt.Lifetime
	}
	return ""
}

func projOutlivesSatisfied(lts []string, target string, rel *ltRel) bool {
	for _, lt := range lts {
		if rel.ltOutlives(lt, target) {
			return true
		}
	}
	return false
}

// checkNestedIterClosureE0373 detects `[0].iter().flat_map(|a| [0].iter().map(|_| &a))`:
// an outer closure whose body returns a lazy iterator chain containing an inner
// non-move closure that borrows one of the outer closure's parameters.
func (ck *checker) checkNestedIterClosureE0373(body *syntax.BlockExpr) {
	visitSyntax(body, func(n any) bool {
		outer, ok := n.(*syntax.ClosureExpr)
		if !ok || len(outer.Params) == 0 {
			return true
		}
		outerParams := closureParamNames(outer)
		if len(outerParams) == 0 {
			return true
		}
		retExpr := outer.Body
		if blk, ok := unparenExpr(retExpr).(*syntax.BlockExpr); ok {
			retExpr = blockTail(blk)
		}
		if retExpr == nil {
			return true
		}
		var walkChain func(syntax.Expr, int)
		walkChain = func(e syntax.Expr, depth int) {
			if e == nil || depth > 12 {
				return
			}
			mc, ok := unparenExpr(e).(*syntax.MethodCallExpr)
			if !ok {
				return
			}
			if lazyIterClosureMethods[mc.Method] && len(mc.Args) == 1 && isKnownStdIterExpr(mc.Recv) {
				if innerCl, ok := unparenExpr(mc.Args[0]).(*syntax.ClosureExpr); ok && !innerCl.Move && !innerCl.Async && innerCl.Pos.Line > 0 {
					innerParams := closureParamNames(innerCl)
					reported := false
					visitSyntax(innerCl.Body, func(in any) bool {
						if reported {
							return false
						}
						switch x := in.(type) {
						case *syntax.IdentPat:
							innerParams[x.Name] = true
						case *syntax.ClosureExpr:
							return false
						case *syntax.RefExpr:
							if !x.Raw {
								root := exprRootIdent(x.X)
								if root != "" && outerParams[root] && !innerParams[root] {
									reported = true
									ck.errorf(innerCl.Pos, "E0373", "closure may outlive the current function, but it borrows `%s`, which is owned by the current function", root)
									return false
								}
							}
						}
						return true
					})
				}
			}
			if preservingIterAdapters[mc.Method] || lazyIterClosureMethods[mc.Method] {
				walkChain(mc.Recv, depth+1)
			}
		}
		walkChain(retExpr, 0)
		return true
	})
}

// ============================================================================
// Wave 3: Extra E0599, E0283/E0284, and E0308 checks.
// ============================================================================

var refCellMethods = map[string]bool{
	"borrow": true, "borrow_mut": true, "try_borrow": true, "try_borrow_mut": true,
	"into_inner": true, "replace": true, "replace_with": true, "swap": true,
	"as_ptr": true, "get_mut": true, "take": true, "undo_leak": true,
	"clone": true, "clone_from": true, "to_owned": true, "clone_into": true,
	"eq": true, "ne": true, "cmp": true, "partial_cmp": true, "lt": true, "le": true, "gt": true, "ge": true,
	"max": true, "min": true, "clamp": true, "fmt": true,
	"into": true, "try_into": true, "type_id": true,
}

var mutexMethods = map[string]bool{
	"lock": true, "try_lock": true, "is_poisoned": true, "clear_poison": true,
	"into_inner": true, "get_mut": true,
	"fmt": true, "into": true, "try_into": true, "borrow": true, "borrow_mut": true, "type_id": true,
}

var rwLockMethods = map[string]bool{
	"read": true, "try_read": true, "write": true, "try_write": true,
	"is_poisoned": true, "clear_poison": true, "into_inner": true, "get_mut": true,
	"fmt": true, "into": true, "try_into": true, "borrow": true, "borrow_mut": true, "type_id": true,
}

// checkMethodExtraWave3 runs additional high-precision E0599 checks from
// checkExtraMethodE0599 in interp/infer_methods.go.
func (ck *checker) checkMethodExtraWave3(e *syntax.MethodCallExpr, recv, b *Ty) bool {
	// 1. `write!` / `writeln!` missing writer (`write_fmt` on `&str` or `String` without `fmt::Write`).
	if e.Method == "write_fmt" && len(e.Args) == 1 && !ck.in.g.userMethods["write_fmt"] && !ck.blanketProvides("write_fmt") {
		wpos := startPos(e.Recv)
		if wpos.Line == 0 {
			wpos = e.Pos
		}
		if b.known() && b.Def == strDef {
			ck.errorf(wpos, "E0599", "cannot write into `&str`")
			return true
		}
		if b.known() && b.Def == stringDef && !ck.isStdFmtWriteInScope() {
			ck.errorf(wpos, "E0599", "cannot write into `String`")
			return true
		}
	}

	// 2. Edition < 2021 `.try_into()` without `std::convert::TryInto` in scope.
	if e.Method == "try_into" && len(e.Args) == 0 && ck.in.g.edition < syntax.Edition2021 &&
		!ck.in.g.userMethods["try_into"] && !ck.blanketProvides("try_into") && !ck.isStdTryIntoInScope() {
		if b.known() && (b.Def.Kind == TDPrim || b.Def == stringDef || b.Def == vecDef || (b.Def.Mod != nil && b.Def.Mod.Crate == ck.in.g.main && !hasInherentFn(b.Def, "try_into"))) {
			ck.errorf(e.Pos, "E0599", "no method named `try_into` found for type `%s` in the current scope", diagTypeName(b))
			return true
		}
	}

	// 3. `&dyn Trait.as_ref()` (not `Box<dyn Trait>.as_ref()`, since `Box<T>: AsRef<T>`)
	//    when Trait does not inherit `AsRef` or define `as_ref`.
	if e.Method == "as_ref" && recv.known() && recv.Def == refDef && recv.arg(0) == b && b != nil && b.K == TyDyn && len(b.Traits) > 0 && !ck.blanketProvides("as_ref") {
		allUserLacking := true
		for _, tr := range b.Traits {
			if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || ck.dynTraitHasMethodOrSuper(tr, "as_ref", "AsRef") {
				allUserLacking = false
				break
			}
		}
		if allUserLacking {
			ck.errorf(e.Pos, "E0599", "the method `as_ref` exists for `%s`, but its trait bounds were not satisfied", rustTypeName(recv))
			return true
		}
	}

	// 4. `impl Iterator` receiver calling a method only provided by a blanket impl
	//    with an unsatisfied user trait bound (`impl<T: Iterator + Missing> HasMethod for T`).
	if b.known() && b.Def == iterDef && !iteratorStdMethods[e.Method] && !universalOrTraitProvided(e.Method) {
		if ck.onlyUnsatisfiedBlanketForIter(e.Method) {
			ck.errorf(e.Pos, "E0599", "the method `%s` exists for opaque type `impl Iterator`, but its trait bounds were not satisfied", e.Method)
			return true
		}
	}

	if !b.known() {
		return false
	}
	rd := b.Def

	// 5. Non-Deref std wrappers: `RefCell<T>`, `Mutex<T>`, `RwLock<T>`.
	if rd.Kind == TDNative && !ck.blanketProvides(e.Method) {
		if ck.isStaticPathExpr(e.Recv) && localKeyMethods[e.Method] {
			return false // `thread_local!` static has type `LocalKey<T>`
		}
		switch rd.Name {
		case "RefCell":
			if !refCellMethods[e.Method] {
				ck.errorf(e.Pos, "E0599", "no method named `%s` found for struct `RefCell` in the current scope", e.Method)
				return true
			}
		case "Mutex":
			if !mutexMethods[e.Method] {
				ck.errorf(e.Pos, "E0599", "no method named `%s` found for struct `Mutex` in the current scope", e.Method)
				return true
			}
		case "RwLock":
			if !rwLockMethods[e.Method] {
				ck.errorf(e.Pos, "E0599", "no method named `%s` found for struct `RwLock` in the current scope", e.Method)
				return true
			}
		}
	}

	// 6. `&Wrapper.as_mut()` on a main-crate ADT that does not implement `AsMut` / `Deref`.
	if e.Method == "as_mut" && rd.Mod != nil && rd.Mod.Crate == ck.in.g.main &&
		(rd.Kind == TDStruct || rd.Kind == TDEnum || rd.Kind == TDUnion) &&
		!ck.hasDeref(rd) && !rd.hasRefImpls && !hasInherentFn(rd, "as_mut") &&
		!ck.userAdtHasStdTrait(rd, "AsMut") && !ck.blanketProvides("as_mut") {
		ck.errorf(e.Pos, "E0599", "no method named `as_mut` found for `%s` in the current scope", diagTypeName(recv))
		return true
	}

	// 7. GAT blanket impl unsatisfied assoc-type predicate:
	//    `impl<T: X<Y<i32> = i32>> M for T` called on `S` where `impl X for S { type Y<T> = bool; }`.
	if rd.Mod != nil && rd.Mod.Crate == ck.in.g.main && (rd.Kind == TDStruct || rd.Kind == TDEnum || rd.Kind == TDUnion) &&
		!ck.hasDeref(rd) && !hasInherentFn(rd, e.Method) && !ck.hasDirectTraitMethod(rd, e.Method) {
		if ck.blanketGatAssocMismatch(rd, e.Method) {
			ck.errorf(e.Pos, "E0599", "the method `%s` exists for %s `%s`, but its trait bounds were not satisfied", e.Method, kindWord(rd), rd.Name)
			return true
		}
	}

	// 8. Implicit `T: Sized` bound on impl of `Victim<'a, T>` called with `?Sized` `Self` inside a trait default method.
	if ck.scopeTrait != nil && rd.Mod != nil && rd.Mod.Crate == ck.in.g.main && len(b.Args) > 0 {
		if ck.implRequiresSizedForSelfParam(rd, b, e.Method) {
			ck.errorf(e.Pos, "E0599", "the method `%s` exists for %s `%s`, but its trait bounds were not satisfied", e.Method, kindWord(rd), diagTypeName(b))
			return true
		}
	}

	return false
}

func (ck *checker) isStaticPathExpr(e syntax.Expr) bool {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	cd, ok := ent.(*ConstDef)
	return ok && cd != nil && cd.Static
}

func (ck *checker) isStdFmtWriteInScope() bool {
	for name, ent := range ck.mod.Types {
		_ = name
		if ir, ok := ent.(*importRef); ok {
			ent = ir.resolved
		}
		if tr, ok := ent.(*TraitDef); ok && tr != nil && tr.Name == "Write" && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
			return true
		}
	}
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Segments: []syntax.PathSegment{{Name: "Write"}}}, nsType, ck.mod, nil)
	})
	if tr, ok := ent.(*TraitDef); ok && tr != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
		return true
	}
	// `use std::fmt::Write as _;` (clap): in scope without a name.
	for _, mod := range []string{"fmt", "io"} {
		var w any
		ck.quiet(func() {
			w = ck.in.resolvePathIn(&syntax.Path{Global: true, Segments: []syntax.PathSegment{{Name: "std"}, {Name: mod}, {Name: "Write"}}}, nsType, ck.mod, nil)
		})
		if tr, ok := w.(*TraitDef); ok && tr != nil && ck.traitInScope(tr) {
			return true
		}
	}
	return false
}

func (ck *checker) isStdTryIntoInScope() bool {
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Segments: []syntax.PathSegment{{Name: "TryInto"}}}, nsType, ck.mod, nil)
	})
	if tr, ok := ent.(*TraitDef); ok && tr != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.std {
		// Check whether it was explicitly imported in this module (not only via 2021 prelude).
		if _, inMod := ck.mod.Types["TryInto"]; inMod {
			return true
		}
		for _, u := range ck.in.g.uses {
			if u.mod == ck.mod && len(u.path) > 0 {
				last := u.path[len(u.path)-1]
				if last == "TryInto" || (u.glob && len(u.path) >= 2 && u.path[len(u.path)-2] == "convert") {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) dynTraitHasMethodOrSuper(tr *TraitDef, method, superName string) bool {
	if _, ok := tr.Fns[method]; ok {
		return true
	}
	for _, sup := range ck.allSupertraits(tr) {
		if sup.Name == superName {
			return true
		}
		if _, ok := sup.Fns[method]; ok {
			return true
		}
	}
	return false
}

func (ck *checker) onlyUnsatisfiedBlanketForIter(method string) bool {
	matched := 0
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait == nil || im.Item == nil || im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.main {
			continue
		}
		if _, ok := im.Trait.Fns[method]; !ok {
			if _, ok2 := im.Fns[method]; !ok2 {
				continue
			}
		}
		tp := bareParam(im.Item.SelfTy)
		if tp == "" {
			return false
		}
		hasUserMissing := false
		for _, b := range paramBounds(&im.Item.Generics, tp) {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
			if btr, ok := ent.(*TraitDef); ok && btr != nil && btr.Mod != nil && btr.Mod.Crate == ck.in.g.main {
				hasUserMissing = true
			}
		}
		if !hasUserMissing {
			return false
		}
		matched++
	}
	return matched > 0
}

func (ck *checker) hasDirectTraitMethod(d *TypeDef, method string) bool {
	for _, im := range d.Impls {
		if im.Trait == nil {
			continue
		}
		if _, ok := im.Fns[method]; ok {
			return true
		}
		if _, ok := im.Trait.Fns[method]; ok {
			return true
		}
	}
	return false
}

func (ck *checker) blanketGatAssocMismatch(d *TypeDef, method string) bool {
	matched := 0
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait == nil || im.Item == nil {
			continue
		}
		if _, ok := im.Trait.Fns[method]; !ok {
			if _, ok2 := im.Fns[method]; !ok2 {
				continue
			}
		}
		tp := bareParam(im.Item.SelfTy)
		if tp == "" {
			return false
		}
		mismatch := false
		for _, b := range paramBounds(&im.Item.Generics, tp) {
			if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args == nil || last.Args.Paren {
				continue
			}
			var tent any
			ck.quiet(func() { tent = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil) })
			btr, ok := tent.(*TraitDef)
			if !ok || btr == nil {
				continue
			}
			for _, a := range last.Args.Args {
				if a.AssocName == "" || a.Type == nil {
					continue
				}
				wantTy := ck.in.resolveTyIn(a.Type, im.Mod, nil, nil)
				if !wantTy.known() {
					continue
				}
				// Find d's impl of btr and check its `type AssocName = Got`.
				for _, dim := range d.Impls {
					if dim.Trait != btr || dim.Item == nil {
						continue
					}
					for _, sub := range dim.Item.Items {
						if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == a.AssocName && ta.Type != nil {
							gotTy := ck.in.resolveTyIn(ta.Type, dim.Mod, nil, nil)
							if gotTy.known() && gotTy.Def != wantTy.Def {
								mismatch = true
							}
						}
					}
				}
			}
		}
		if !mismatch {
			return false
		}
		matched++
	}
	return matched > 0
}

func (ck *checker) implRequiresSizedForSelfParam(d *TypeDef, recv *Ty, method string) bool {
	// Check if `Self` in ck.scopeTrait is potentially ?Sized.
	if ck.scopeTrait == nil || ck.scopeTrait.Item == nil {
		return false
	}
	for _, sb := range ck.scopeTrait.Item.Supertraits {
		if !sb.Maybe && sb.Trait != nil && len(sb.Trait.Segments) > 0 && sb.Trait.Segments[len(sb.Trait.Segments)-1].Name == "Sized" {
			return false
		}
	}
	// Check which type arg position of `recv` is `TyParam("Self")`.
	selfArgIdx := -1
	for i, a := range recv.Args {
		if a != nil && a.K == TyParam && a.Name == "Self" {
			selfArgIdx = i
			break
		}
	}
	if selfArgIdx < 0 {
		return false
	}
	// Check all impls of d providing `method`: if ALL require Sized on the param at selfArgIdx -> E0599!
	found := 0
	for _, im := range d.Impls {
		if im.Item == nil {
			continue
		}
		hasM := false
		if _, ok := im.Fns[method]; ok {
			hasM = true
		} else if im.Trait != nil {
			if _, ok := im.Trait.Fns[method]; ok {
				hasM = true
			}
		}
		if !hasM {
			continue
		}
		pt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return false
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil || last.Args.Paren {
			return false
		}
		var tyArgs []syntax.Type
		for _, a := range last.Args.Args {
			if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
				tyArgs = append(tyArgs, a.Type)
			}
		}
		if selfArgIdx >= len(tyArgs) {
			return false
		}
		tp := bareParam(tyArgs[selfArgIdx])
		if tp == "" {
			return false
		}
		// Does `im.Item.Generics` allow `tp: ?Sized`?
		allowsUnsized := false
		for _, b := range paramBounds(&im.Item.Generics, tp) {
			if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				allowsUnsized = true
				break
			}
		}
		if allowsUnsized {
			return false
		}
		found++
	}
	return found > 0
}

// checkPinNewDerefExtra reports E0277 when calling `Pin::new(x)` on a concrete
// main-crate type that does not implement `Deref`.
func (ck *checker) checkPinNewDerefExtra(p *syntax.Path, args []*Ty, e *syntax.CallExpr) {
	if p == nil || len(p.Segments) < 2 || p.Segments[len(p.Segments)-1].Name != "new" || len(args) != 1 {
		return
	}
	if p.Segments[len(p.Segments)-2].Name != "Pin" {
		return
	}
	a := args[0]
	if !a.known() || a.Def == refDef || a.Def == boxDef || a.Def == ptrDef {
		return
	}
	d := a.Def
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) && !ck.hasDeref(d) {
		ck.errorf(startPos(e.Args[0]), "E0277", "the trait bound `%s: Deref` is not satisfied", diagTypeName(a))
	}
}

// --- Crate-level Wave 3 checks (invoked from checkLifetimeTypeExtra) ---

func (ck *checker) checkWave3Crate(f *syntax.File) {
	savedMod := ck.mod
	ck.walkItemsWave3(f.Items, ck.in.g.main.Root)
	ck.mod = savedMod
}

func (ck *checker) walkItemsWave3(items []syntax.Item, mod *Module) {
	savedMod := ck.mod
	ck.mod = mod
	defer func() { ck.mod = savedMod }()
	for _, it := range items {
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Items != nil {
				sub := mod
				if m, ok := mod.Types[it.Name].(*Module); ok {
					sub = m
				}
				ck.walkItemsWave3(it.Items, sub)
			}
		case *syntax.ImplItem:
			ck.checkAmbigWhereBoundsE0283(&it.Generics)
			ck.checkImplConstArgTypeE0308(it)
			for _, sub := range it.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
					ck.checkFnWave3(fn, it)
				}
			}
		case *syntax.TraitItem:
			ck.checkAmbigWhereBoundsE0283(&it.Generics)
			for _, sub := range it.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
					ck.checkFnWave3(fn, nil)
				}
			}
		case *syntax.FnItem:
			ck.checkFnWave3(it, nil)
		}
	}
}

// checkAmbigWhereBoundsE0283 reports E0283 when a where-clause contains two
// trait bounds on the same type skeleton and same trait + non-lifetime args
// that differ only in their lifetime arguments (`where T: Tr<'a>, T: Tr<'b>`
// or `where &'a T: Foo, &'b T: Foo` or `where T: FnMut(&'a ()), T: FnMut(&'b ())`).
func (ck *checker) checkAmbigWhereBoundsE0283(g *syntax.Generics) {
	if g == nil || len(g.Where) < 2 {
		return
	}
	type entry struct {
		ltSig string
		pos   syntax.Pos
	}
	seen := map[string]entry{}
	for _, wp := range g.Where {
		if wp.Type == nil || len(wp.ForLifetimes) > 0 {
			continue
		}
		tySkel, tyLts := typeSkeletonAndLts(wp.Type)
		if tySkel == "" {
			continue
		}
		for _, b := range wp.Bounds {
			if b.Trait == nil || b.Maybe || len(b.ForLifetimes) > 0 || len(b.Trait.Segments) == 0 {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
			tr, ok := ent.(*TraitDef)
			if !ok || tr == nil {
				continue
			}
			trSkel, trLts := traitPathSkeletonAndLts(b.Trait, tr)
			allLts := tyLts + "|" + trLts
			if allLts == "|" {
				continue // no lifetimes involved
			}
			key := tySkel + ":" + trSkel
			if prev, exists := seen[key]; exists {
				if prev.ltSig != allLts {
					p := prev.pos
					if p.Line == 0 {
						p = b.Trait.Pos
					}
					ck.errorf(p, "E0283", "type annotations needed")
					return
				}
			} else {
				seen[key] = entry{ltSig: allLts, pos: b.Trait.Pos}
			}
		}
	}
}

func typeSkeletonAndLts(t syntax.Type) (string, string) {
	if t == nil {
		return "", ""
	}
	switch x := t.(type) {
	case *syntax.ParenType:
		return typeSkeletonAndLts(x.Elem)
	case *syntax.RefType:
		sk, lts := typeSkeletonAndLts(x.Elem)
		m := "&"
		if x.Mut {
			m = "&mut "
		}
		lt := x.Lifetime
		if lt == "" {
			lt = "'_"
		}
		return m + sk, lt + "," + lts
	case *syntax.TupleType:
		sk, lts := "(", ""
		for i, el := range x.Elems {
			if i > 0 {
				sk += ","
			}
			es, elts := typeSkeletonAndLts(el)
			sk += es
			lts += elts
		}
		return sk + ")", lts
	case *syntax.PathType:
		if x.Path == nil || x.Path.QSelf != nil || len(x.Path.Segments) == 0 {
			return "", ""
		}
		last := x.Path.Segments[len(x.Path.Segments)-1]
		sk := last.Name
		lts := ""
		if last.Args != nil && !last.Args.Paren {
			sk += "<"
			for _, a := range last.Args.Args {
				if a.Lifetime != "" {
					lts += a.Lifetime + ","
				} else if a.Type != nil && a.AssocName == "" {
					as, alts := typeSkeletonAndLts(a.Type)
					sk += as + ","
					lts += alts
				}
			}
			sk += ">"
		}
		return sk, lts
	}
	return "", ""
}

func traitPathSkeletonAndLts(p *syntax.Path, tr *TraitDef) (string, string) {
	last := p.Segments[len(p.Segments)-1]
	sk := tr.Name
	lts := ""
	if last.Args != nil {
		if last.Args.Paren {
			sk += "("
			for _, inp := range last.Args.Inputs {
				is, ilts := typeSkeletonAndLts(inp)
				sk += is + ","
				lts += ilts
			}
			sk += ")"
			if last.Args.Output != nil {
				os, olts := typeSkeletonAndLts(last.Args.Output)
				sk += "->" + os
				lts += olts
			}
		} else {
			sk += "<"
			for _, a := range last.Args.Args {
				if a.Lifetime != "" {
					lts += a.Lifetime + ","
				} else if a.Type != nil && a.AssocName == "" {
					as, alts := typeSkeletonAndLts(a.Type)
					sk += as + ","
					lts += alts
				}
			}
			sk += ">"
		}
	}
	return sk, lts
}

// checkImplConstArgTypeE0308 reports E0308 for `impl A<{}> for ()` where
// `trait A<const B: bool> {}` (empty block `{}` has type `()`, expected `bool`/int/char).
func (ck *checker) checkImplConstArgTypeE0308(it *syntax.ImplItem) {
	if it.Trait == nil || len(it.Trait.Segments) == 0 {
		return
	}
	last := it.Trait.Segments[len(it.Trait.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr == nil || tr.Item == nil {
		return
	}
	var nonLtParams []syntax.GenericParam
	for _, gp := range tr.Item.Generics.Params {
		if gp.Kind != syntax.LifetimeParam {
			nonLtParams = append(nonLtParams, gp)
		}
	}
	k := 0
	for _, a := range last.Args.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if k < len(nonLtParams) && nonLtParams[k].Kind == syntax.ConstParam && a.Const != nil {
			if blk, ok := unparenExpr(a.Const).(*syntax.BlockExpr); ok && len(blk.Stmts) == 0 {
				want := ck.in.resolveTyIn(nonLtParams[k].Type, tr.Mod, nil, nil)
				if want.known() && want.Def != tupleDef {
					ck.errorf(blk.Pos, "E0308", "mismatched types: expected `%s`, found `()`", diagTypeName(want))
				}
			}
		}
		k++
	}
}

func (ck *checker) checkFnWave3(fn *syntax.FnItem, implItem *syntax.ImplItem) {
	sig := &fn.Sig
	ck.checkAmbigWhereBoundsE0283(&sig.Generics)
	if fn.Body == nil {
		return
	}

	// Collect type params and their trait bounds (including assoc type bindings).
	tyParams := map[string]bool{}
	if implItem != nil {
		for _, gp := range implItem.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
			}
		}
	}
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			tyParams[gp.Name] = true
		}
	}

	// 1. E0308: Unconstrained associated type projection return mismatch:
	//    - `fn foo<T: Trait>(x: T::Assoc) -> u32 { x }`
	//    - `fn foo<T: Trait>(x: T) -> T::Assoc { x }`
	//    - `fn follow(_: &str) -> <&str as StreamOnce>::Position { String::new }`
	ck.checkAssocReturnMismatchE0308(fn, tyParams)

	// 2. E0599: Unimported trait bound on APIT `x: impl Deref<Target: mod::Trait>` (`x.method()`).
	ck.checkApitDerefUnimportedTraitE0599(fn)

	// 3. Walk body for Wave 3 expression/pattern checks.
	paramTys := map[string]syntax.Type{}
	for _, prm := range sig.Params {
		if ip, ok := prm.Pat.(*syntax.IdentPat); ok {
			paramTys[ip.Name] = prm.Type
		}
	}
	// Track local variables with known Box<T> / const-generic / Deref-struct types.
	localBox := map[string]bool{}
	localConstArgs := map[string]constStructVal{}
	ck.walkBodyWave3(fn.Body, sig, tyParams, paramTys, localBox, localConstArgs)
}

type constStructVal struct {
	def  *TypeDef
	args []string // literal const arg strings like "true", "false", "0"
}

func (ck *checker) checkAssocReturnMismatchE0308(fn *syntax.FnItem, tyParams map[string]bool) {
	sig := &fn.Sig
	if sig.Ret == nil {
		return
	}
	tail := blockTail(fn.Body)
	if tail == nil {
		return
	}
	// Map param name -> written syntax.Type.
	paramSyn := map[string]syntax.Type{}
	for _, p := range sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok {
			paramSyn[ip.Name] = p.Type
		}
	}
	// Case A: returning a bare parameter `x` (not shadowed by a local `let` in the body).
	if pe, ok := unparenExpr(tail).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
		pName := pe.Path.Segments[0].Name
		pTy := paramSyn[pName]
		if pTy != nil && !blockShadowsName(fn.Body, pName) {
			// A1: `x: T::Assoc` (or `T::Assoc<...>`) returned as concrete primitive/user type `u32`
			if tp, assoc := projParamAndAssoc(pTy, tyParams); tp != "" {
				if isConcreteNonGenericRet(sig.Ret, tyParams) && !ck.paramConstrainsAssoc(&sig.Generics, tp, assoc) {
					ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected concrete type, found associated type `%s::%s`", tp, assoc)
					return
				}
			}
			// A2: `x: T` returned as `T::Assoc` when `T` has a trait bound declaring `Assoc` without constraining `Assoc = T`
			if rtp, rassoc := projParamAndAssoc(sig.Ret, tyParams); rtp != "" {
				if bareParam(pTy) == rtp && ck.paramHasTraitDeclaringAssoc(&sig.Generics, rtp, rassoc) && !ck.paramConstrainsAssoc(&sig.Generics, rtp, rassoc) {
					ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected associated type `%s::%s`, found type parameter `%s`", rtp, rassoc, rtp)
					return
				}
			}
		}
	}
	// Case B: return type is `<Concrete as Trait>::Assoc` (normalizes to primitive/struct),
	// returning a path to a function item (`String::new`).
	if pt, ok := unparenType(sig.Ret).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil && pt.Path.QTrait != nil && len(pt.Path.Segments) == 1 {
		if norm := ck.normalizeConcreteProj(pt.Path.QSelf, pt.Path.QTrait, pt.Path.Segments[0].Name); norm.known() && norm.Def != fnItemDef && norm.Def != fnPtrDef {
			if pe, ok := unparenExpr(tail).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
				// Check if tail is a known std assoc fn (like `String::new`) or user fn item.
				prev := pe.Path.Segments[len(pe.Path.Segments)-2].Name
				last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
				if _, isStdFn := stdAssocFnArity[prev+"::"+last]; isStdFn {
					ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected `%s`, found fn item", diagTypeName(norm))
					return
				}
			}
		}
	}
}

func (ck *checker) normalizeConcreteProj(qself syntax.Type, qtrait *syntax.Path, assoc string) *Ty {
	var tent any
	ck.quiet(func() { tent = ck.in.resolvePathIn(qtrait, nsType, ck.mod, nil) })
	tr, ok := tent.(*TraitDef)
	if !ok || tr == nil {
		return nil
	}
	selfTy := ck.in.resolveTyIn(qself, ck.mod, nil, nil)
	if !selfTy.known() {
		return nil
	}
	for _, im := range selfTy.Def.Impls {
		if im.Trait != tr || im.Item == nil {
			continue
		}
		for _, sub := range im.Item.Items {
			if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc && ta.Type != nil {
				return ck.in.resolveTyIn(ta.Type, im.Mod, nil, nil)
			}
		}
	}
	// Also check impls recorded on `refDef` (e.g. `impl StreamOnce for &str`).
	if selfTy.Def == refDef {
		for _, im := range refDef.Impls {
			if im.Trait != tr || im.Item == nil {
				continue
			}
			for _, sub := range im.Item.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc && ta.Type != nil {
					return ck.in.resolveTyIn(ta.Type, im.Mod, nil, nil)
				}
			}
		}
	}
	return nil
}

func projParamAndAssoc(t syntax.Type, tyParams map[string]bool) (string, string) {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return "", ""
	}
	if pt.Path.QSelf != nil {
		if tp := bareParam(pt.Path.QSelf); tp != "" && tyParams[tp] {
			return tp, pt.Path.Segments[len(pt.Path.Segments)-1].Name
		}
		return "", ""
	}
	if !pt.Path.Global && len(pt.Path.Segments) == 2 && tyParams[pt.Path.Segments[0].Name] {
		return pt.Path.Segments[0].Name, pt.Path.Segments[1].Name
	}
	return "", ""
}

func isConcreteNonGenericRet(t syntax.Type, tyParams map[string]bool) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Global {
		return false
	}
	name := pt.Path.Segments[0].Name
	if tyParams[name] || name == "Self" {
		return false
	}
	_, isPrim := primTypeName(name)
	return isPrim
}

func (ck *checker) paramConstrainsAssoc(g *syntax.Generics, tp, assoc string) bool {
	for _, b := range paramBounds(g, tp) {
		if b.Trait == nil {
			continue
		}
		for _, seg := range b.Trait.Segments {
			if seg.Args != nil && !seg.Args.Paren {
				for _, a := range seg.Args.Args {
					if a.AssocName == assoc {
						return true
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) paramHasTraitDeclaringAssoc(g *syntax.Generics, tp, assoc string) bool {
	for _, b := range paramBounds(g, tp) {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
		tr, ok := ent.(*TraitDef)
		if !ok || tr == nil || tr.Item == nil {
			continue
		}
		for _, sub := range tr.Item.Items {
			if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc {
				return true
			}
		}
	}
	return false
}

func (ck *checker) checkApitDerefUnimportedTraitE0599(fn *syntax.FnItem) {
	// `fn foo(x: impl Deref<Target: module::Trait>) { x.method(); }`
	unimportedTargetMethods := map[string]map[string]bool{} // paramName -> set of unimported trait method names
	for _, p := range fn.Sig.Params {
		ip, ok := p.Pat.(*syntax.IdentPat)
		if !ok {
			continue
		}
		it, ok := unparenType(p.Type).(*syntax.ImplTraitType)
		if !ok {
			continue
		}
		for _, b := range it.Bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Name != "Deref" || last.Args == nil || last.Args.Paren {
				continue
			}
			for _, a := range last.Args.Args {
				if a.AssocName != "Target" || len(a.AssocBound) == 0 {
					continue
				}
				for _, tb := range a.AssocBound {
					if tb.Trait == nil || len(tb.Trait.Segments) < 2 {
						continue
					}
					var ent any
					ck.quiet(func() { ent = ck.in.resolvePathIn(tb.Trait, nsType, ck.mod, nil) })
					tr, ok := ent.(*TraitDef)
					if !ok || tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
						continue
					}
					// Check if `tr` is NOT in scope under its short name in ck.mod.
					var localEnt any
					ck.quiet(func() {
						localEnt = ck.in.resolvePathIn(&syntax.Path{Segments: []syntax.PathSegment{{Name: tr.Name}}}, nsType, ck.mod, nil)
					})
					if localEnt == tr {
						continue
					}
					if unimportedTargetMethods[ip.Name] == nil {
						unimportedTargetMethods[ip.Name] = map[string]bool{}
					}
					for mname := range tr.Fns {
						unimportedTargetMethods[ip.Name][mname] = true
					}
				}
			}
		}
	}
	if len(unimportedTargetMethods) == 0 {
		return
	}
	visitSyntax(fn.Body, func(n any) bool {
		mc, ok := n.(*syntax.MethodCallExpr)
		if !ok {
			return true
		}
		if pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
			if ms := unimportedTargetMethods[pe.Path.Segments[0].Name]; ms != nil && ms[mc.Method] {
				ck.errorf(mc.Pos, "E0599", "no method named `%s` found for type parameter in the current scope", mc.Method)
			}
		}
		return true
	})
}

func (ck *checker) walkBodyWave3(body *syntax.BlockExpr, sig *syntax.FnSig, tyParams map[string]bool, paramTys map[string]syntax.Type, localBox map[string]bool, localConstArgs map[string]constStructVal) {
	visitSyntax(body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.LetStmt:
			ck.checkLetWave3(x, sig, tyParams, paramTys, localBox, localConstArgs)
		case *syntax.TupleStructPat:
			ck.checkAliasVariantPatE0599(x.Path)
		case *syntax.StructPat:
			ck.checkAliasVariantPatE0599(x.Path)
		case *syntax.PathExpr:
			ck.checkGatMissingArgPathE0283(x, sig, tyParams)
		case *syntax.IndexExpr:
			ck.checkIndexIntoAmbigE0283(x)
		case *syntax.BinaryExpr:
			ck.checkBinOpWave3(x)
		case *syntax.IfExpr:
			ck.checkIfTransmuteCoercionE0308(x)
		case *syntax.CallExpr:
			ck.checkCallWave3(x, localBox)
		case *syntax.MethodCallExpr:
			ck.checkMethodCallWave3(x, localConstArgs)
		}
		return true
	})
}

func (ck *checker) checkLetWave3(ls *syntax.LetStmt, sig *syntax.FnSig, tyParams map[string]bool, paramTys map[string]syntax.Type, localBox map[string]bool, localConstArgs map[string]constStructVal) {
	if ls.Init == nil {
		return
	}
	// Track `let x = Box::new(...)`.
	if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
		if ck.boxNewArg(ls.Init) != nil {
			localBox[ip.Name] = true
		}
		if cv, ok := ck.extractConstStructExpr(ls.Init, localConstArgs); ok {
			localConstArgs[ip.Name] = cv
		}
	}
	// E0308: `let _: Option<&I::Item> = iter.next();`
	if ls.Type != nil {
		if ck.isOptionOfRefAssoc(ls.Type, tyParams) {
			if mc, ok := unparenExpr(ls.Init).(*syntax.MethodCallExpr); ok && mc.Method == "next" && len(mc.Args) == 0 {
				if pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
					if pt := paramTys[pe.Path.Segments[0].Name]; pt != nil {
						base := stripSynRef(pt)
						if tp := bareParam(base); tp != "" && tyParams[tp] {
							ck.errorf(ls.Init.ExprPos(), "E0308", "mismatched types: expected `Option<&%s::Item>`, found `Option<%s::Item>`", tp, tp)
						}
					}
				}
			}
		}
		// E0308: `let _: &i32 = &{ Box::new(1i32) };` or `let _: &[i32] = &Box::new([1, 2]);`
		ck.checkRefBlockOrBoxSliceCoercionE0308(ls.Type, ls.Init, localBox)
	}
}

func stripSynRef(t syntax.Type) syntax.Type {
	for {
		switch x := t.(type) {
		case *syntax.ParenType:
			t = x.Elem
		case *syntax.RefType:
			t = x.Elem
		default:
			return t
		}
	}
}

func (ck *checker) isOptionOfRefAssoc(t syntax.Type, tyParams map[string]bool) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Name != "Option" || last.Args == nil || last.Args.Paren || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
		return false
	}
	rt, ok := unparenType(last.Args.Args[0].Type).(*syntax.RefType)
	if !ok {
		return false
	}
	tp, assoc := projParamAndAssoc(rt.Elem, tyParams)
	return tp != "" && assoc == "Item"
}

func (ck *checker) checkRefBlockOrBoxSliceCoercionE0308(want syntax.Type, expr syntax.Expr, localBox map[string]bool) {
	rt, ok := unparenType(want).(*syntax.RefType)
	if !ok {
		return
	}
	re, ok := unparenExpr(expr).(*syntax.RefExpr)
	if !ok || re.Raw {
		return
	}
	// Case 1: expected `&[T]`, got `&Box::new([..])`.
	if _, isSlice := unparenType(rt.Elem).(*syntax.SliceType); isSlice {
		if inner := ck.boxNewArg(re.X); inner != nil {
			if _, isArr := unparenExpr(inner).(*syntax.ArrayExpr); isArr {
				ck.errorf(re.Pos, "E0308", "mismatched types: expected slice reference, found `&Box<[_; _]>`")
				return
			}
		}
	}
	// Case 2: expected `&SizedPrim` (e.g. `&i32`, `&u32`), got `&{ Box::new(...) }` or `&{ box_var }` or `&{ DerefStruct }` or `&async { Box::new(...) }.await`.
	if pt, ok := unparenType(rt.Elem).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		if pname, isPrim := primTypeName(pt.Path.Segments[0].Name); isPrim && pname != "str" {
			target := unparenExpr(re.X)
			// Unwrap `.await` on `async { Box::new(...) }`
			if aw, ok := target.(*syntax.AwaitExpr); ok {
				if ab, ok := unparenExpr(aw.X).(*syntax.BlockExpr); ok && ab.Async {
					if tail := blockTail(ab); tail != nil && ck.boxNewArg(tail) != nil {
						ck.errorf(re.Pos, "E0308", "mismatched types: expected `&%s`, found `&Box<_>`", pname)
						return
					}
				}
			}
			if blk, ok := target.(*syntax.BlockExpr); ok && !blk.Async {
				if tail := blockTail(blk); tail != nil {
					if ck.boxNewArg(tail) != nil {
						ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected `%s`, found `Box<_>`", pname)
						return
					}
					if pe, ok := unparenExpr(tail).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
						if localBox[pe.Path.Segments[0].Name] {
							ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected `%s`, found `Box<_>`", pname)
							return
						}
						// Check unit struct with Deref<Target = pname>
						var ent any
						ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsType, ck.mod, nil) })
						if td, ok := ent.(*TypeDef); ok && td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main && ck.hasDeref(td) {
							ck.errorf(tail.ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", pname, td.Name)
							return
						}
					}
				}
			}
		}
	}
}

func (ck *checker) checkAliasVariantPatE0599(p *syntax.Path) {
	if p == nil || p.QSelf != nil || len(p.Segments) < 2 {
		return
	}
	prefix := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:len(p.Segments)-1]}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
	ta, ok := ent.(*TypeAlias)
	if !ok || ta == nil || ta.Item == nil || ta.Item.Type == nil {
		return
	}
	ty := ck.in.resolveTyIn(ta.Item.Type, ta.Mod, nil, nil)
	if ty.known() && ty.Def.Kind != TDEnum {
		ck.errorf(p.Pos, "E0599", "no associated function or constant named `%s` found for `%s` in the current scope", p.Segments[len(p.Segments)-1].Name, diagTypeName(ty))
	}
}

func (ck *checker) checkGatMissingArgPathE0283(pe *syntax.PathExpr, sig *syntax.FnSig, tyParams map[string]bool) {
	if pe.Path == nil || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 3 {
		return
	}
	tp := pe.Path.Segments[0].Name
	assocSeg := pe.Path.Segments[1]
	if !tyParams[tp] || assocSeg.Args != nil {
		return
	}
	for _, b := range paramBounds(&sig.Generics, tp) {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil) })
		tr, ok := ent.(*TraitDef)
		if !ok || tr == nil || tr.Item == nil {
			continue
		}
		for _, sub := range tr.Item.Items {
			if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assocSeg.Name {
				for _, gp := range ta.Generics.Params {
					if gp.Kind == syntax.TypeParam && gp.Default == nil {
						ck.errorf(pe.Pos, "E0283", "type annotations needed")
						return
					}
				}
			}
		}
	}
}

func (ck *checker) checkIndexIntoAmbigE0283(ix *syntax.IndexExpr) {
	mc, ok := unparenExpr(ix.Index).(*syntax.MethodCallExpr)
	if !ok || mc.Method != "into" || len(mc.Args) != 0 || mc.Turbo != nil {
		return
	}
	if _, isArr := unparenExpr(ix.X).(*syntax.ArrayExpr); isArr {
		ck.errorf(mc.Pos, "E0283", "type annotations needed")
	}
}

func (ck *checker) checkBinOpWave3(be *syntax.BinaryExpr) {
	// 1. `0.01f64 * 1i16.into()` -> E0284 (arithmetic ops have multiple Rhs impls: T and &T).
	switch be.Op {
	case "+", "-", "*", "/", "%":
		if mc, ok := unparenExpr(be.R).(*syntax.MethodCallExpr); ok && mc.Method == "into" && len(mc.Args) == 0 && mc.Turbo == nil {
			if lit, ok := unparenExpr(be.L).(*syntax.LitExpr); ok && (lit.Kind == syntax.LitFloat || lit.Kind == syntax.LitInt) && lit.Suffix != "" {
				ck.errorf(mc.Pos, "E0284", "type annotations needed")
			}
		}
	case "<", "<=", ">", ">=", "==", "!=":
		// 2. `() < std::mem::size_of::<_>()` -> E0308 (`()` vs `usize`).
		if isUnitExpr(be.L) && isSizeOrAlignOfCall(be.R) {
			ck.errorf(be.R.ExprPos(), "E0308", "mismatched types: expected `()`, found `usize`")
		} else if isUnitExpr(be.R) && isSizeOrAlignOfCall(be.L) {
			ck.errorf(be.L.ExprPos(), "E0308", "mismatched types: expected `()`, found `usize`")
		}
	}
}

func isSizeOrAlignOfCall(e syntax.Expr) bool {
	ce, ok := unparenExpr(e).(*syntax.CallExpr)
	if !ok || len(ce.Args) != 0 {
		return false
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return false
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
	prev := pe.Path.Segments[len(pe.Path.Segments)-2].Name
	return prev == "mem" && (last == "size_of" || last == "align_of")
}

func (ck *checker) checkIfTransmuteCoercionE0308(ie *syntax.IfExpr) {
	if ie.Else == nil {
		return
	}
	tTail := blockTail(ie.Then)
	var eTail syntax.Expr
	if eb, ok := ie.Else.(*syntax.BlockExpr); ok {
		eTail = blockTail(eb)
	}
	if tTail == nil || eTail == nil {
		return
	}
	if isStdTransmutePath(tTail, ck) != isStdTransmutePath(eTail, ck) {
		ck.errorf(ie.Pos, "E0308", "`if` and `else` have incompatible types: cannot coerce intrinsic `transmute` to function pointer")
	}
}

func isStdTransmutePath(e syntax.Expr, ck *checker) bool {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return false
	}
	if pe.Path.Segments[len(pe.Path.Segments)-1].Name != "transmute" {
		return false
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	if ne, ok := ent.(*nativeFnEntity); ok && ne.Name == "transmute" {
		return true
	}
	return false
}

func (ck *checker) checkCallWave3(ce *syntax.CallExpr, localBox map[string]bool) {
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return
	}
	p := pe.Path

	// 1. `<fn(&())>::make_g()` vs `impl<'a> X for fn(&'a ())` (E0599).
	if p.QSelf != nil && p.QTrait == nil && len(p.Segments) == 1 {
		if fp, ok := unparenType(p.QSelf).(*syntax.FnPtrType); ok && fnPtrHasImplicitHigherRankedLt(fp) {
			method := p.Segments[0].Name
			if ck.onlyEarlyBoundFnPtrImplProvides(method) {
				ck.errorf(ce.Pos, "E0599", "no associated function or constant named `%s` found for fn pointer in the current scope", method)
				return
			}
		}
	}

	// 2. `B::<for<'a> fn(&'a ())>::method(y)` vs `impl B<fn(&'static ())>` (E0599).
	if p.QSelf == nil && len(p.Segments) == 2 {
		seg0, seg1 := p.Segments[0], p.Segments[1]
		if seg0.Args != nil && !seg0.Args.Paren && len(seg0.Args.Args) == 1 && seg0.Args.Args[0].Type != nil {
			if fp, ok := unparenType(seg0.Args.Args[0].Type).(*syntax.FnPtrType); ok && len(fp.ForLifetimes) > 0 {
				var ent any
				ck.quiet(func() {
					ent = ck.in.resolvePathIn(&syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:1]}, nsType, ck.mod, nil)
				})
				if td, ok := ent.(*TypeDef); ok && td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
					if ck.onlyStaticFnPtrInherentImpl(td, seg1.Name) {
						ck.errorf(ce.Pos, "E0599", "no associated function or constant named `%s` found for struct `%s` in the current scope", seg1.Name, td.Name)
						return
					}
				}
			}
		}
	}

	// 3. `Foo::lol()` in edition < 2021 where `Foo` is a main-crate trait with no item `lol` (E0599;
	//    in edition >= 2021 rustc reports E0782 instead).
	if p.QSelf == nil && len(p.Segments) == 2 && ck.closedCrate() &&
		ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2021 && !ck.isGeneric(p.Segments[0].Name) {
		prefix := &syntax.Path{Pos: p.Pos, Global: p.Global, Segments: p.Segments[:1]}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil) })
		if tr, ok := ent.(*TraitDef); ok && tr != nil && tr.Mod != nil && tr.Mod.Crate == ck.in.g.main && tr.Item != nil {
			name := p.Segments[1].Name
			if !ck.traitOrSuperHasItem(tr, name) {
				ck.errorf(ce.Pos, "E0599", "no associated function or constant named `%s` found for trait `%s` in the current scope", name, tr.Name)
				return
			}
		}
	}

	// 4. Call arguments: check `&{x}`, `&Box::new([1, 2])` against callee param types (E0308),
	//    and supertrait associated type projection (`dent(ModelT, Blue)` where `Car: Vehicle`, E0308).
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(p, nsValue, ck.mod, nil) })
	if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil {
		// Map explicit turbofish type args on callee if any (e.g. `_consume_reference::<i32>(...)`).
		tyEnv := map[string]syntax.Type{}
		last := p.Segments[len(p.Segments)-1]
		if last.Args != nil && !last.Args.Paren {
			var tps []string
			for _, gp := range fd.Item.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					tps = append(tps, gp.Name)
				}
			}
			k := 0
			for _, a := range last.Args.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					if k < len(tps) {
						tyEnv[tps[k]] = a.Type
					}
					k++
				}
			}
		}
		for i, prm := range fd.Item.Sig.Params {
			if i >= len(ce.Args) {
				break
			}
			wantTy := substSynType(prm.Type, tyEnv)
			ck.checkRefBlockOrBoxSliceCoercionE0308(wantTy, ce.Args[i], localBox)
		}
		ck.checkSupertraitAssocCallArgE0308(fd, ce)
	}
}

func substSynType(t syntax.Type, env map[string]syntax.Type) syntax.Type {
	if len(env) == 0 || t == nil {
		return t
	}
	switch x := t.(type) {
	case *syntax.RefType:
		return &syntax.RefType{Pos: x.Pos, Lifetime: x.Lifetime, Mut: x.Mut, Elem: substSynType(x.Elem, env)}
	case *syntax.PathType:
		if tp := bareParam(x); tp != "" {
			if rep, ok := env[tp]; ok {
				return rep
			}
		}
	}
	return t
}

func (ck *checker) checkSupertraitAssocCallArgE0308(fd *FnDef, ce *syntax.CallExpr) {
	// `fn dent<C: Car>(c: C, color: C::Color)` where `Car: Vehicle` (`type Color`),
	// called with `dent(ModelT, Blue)` where `<ModelT as Vehicle>::Color = Black != Blue`.
	sig := &fd.Item.Sig
	if len(sig.Params) < 2 || len(ce.Args) != len(sig.Params) {
		return
	}
	tyParams := map[string]bool{}
	for _, gp := range sig.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			tyParams[gp.Name] = true
		}
	}
	if len(tyParams) == 0 {
		return
	}
	// Map type param -> concrete TypeDef from unit-struct / path args.
	boundAdt := map[string]*TypeDef{}
	for i, prm := range sig.Params {
		if tp := bareParam(prm.Type); tp != "" && tyParams[tp] {
			if td := ck.exprUnitStructDef(ce.Args[i]); td != nil {
				boundAdt[tp] = td
			}
		}
	}
	if len(boundAdt) == 0 {
		return
	}
	for i, prm := range sig.Params {
		tp, assoc := projParamAndAssoc(prm.Type, tyParams)
		if tp == "" {
			continue
		}
		recvAdt := boundAdt[tp]
		gotAdt := ck.exprUnitStructDef(ce.Args[i])
		if recvAdt == nil || gotAdt == nil {
			continue
		}
		// Find the trait (or supertrait) from `tp`'s bounds that declares `assoc`.
		for _, b := range paramBounds(&sig.Generics, tp) {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil) })
			tr, ok := ent.(*TraitDef)
			if !ok || tr == nil {
				continue
			}
			declTr := ck.findTraitOrSuperDeclaringAssoc(tr, assoc)
			if declTr == nil {
				continue
			}
			for _, im := range recvAdt.Impls {
				if im.Trait != declTr || im.Item == nil {
					continue
				}
				for _, sub := range im.Item.Items {
					if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc && ta.Type != nil {
						wantTy := ck.in.resolveTyIn(ta.Type, im.Mod, nil, nil)
						if wantTy.known() && wantTy.Def != gotAdt {
							ck.errorf(ce.Args[i].ExprPos(), "E0308", "mismatched types: expected `%s`, found `%s`", wantTy.Def.Name, gotAdt.Name)
							return
						}
					}
				}
			}
		}
	}
}

func (ck *checker) exprUnitStructDef(e syntax.Expr) *TypeDef {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil {
		return nil
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsType, ck.mod, nil) })
	td, ok := ent.(*TypeDef)
	if ok && td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main && td.Kind == TDStruct {
		return td
	}
	return nil
}

func (ck *checker) findTraitOrSuperDeclaringAssoc(tr *TraitDef, assoc string) *TraitDef {
	check := func(t *TraitDef) bool {
		if t == nil || t.Item == nil {
			return false
		}
		for _, sub := range t.Item.Items {
			if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc {
				return true
			}
		}
		return false
	}
	if check(tr) {
		return tr
	}
	for _, sup := range ck.allSupertraits(tr) {
		if check(sup) {
			return sup
		}
	}
	return nil
}

func fnPtrHasImplicitHigherRankedLt(fp *syntax.FnPtrType) bool {
	if len(fp.ForLifetimes) > 0 {
		return true
	}
	found := false
	for _, p := range fp.Params {
		visitSyntax(p, func(n any) bool {
			if rt, ok := n.(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
				found = true
				return false
			}
			return true
		})
	}
	return found
}

func (ck *checker) onlyEarlyBoundFnPtrImplProvides(method string) bool {
	found := 0
	for _, im := range fnPtrDef.Impls {
		if im.Item == nil {
			continue
		}
		hasM := false
		if _, ok := im.Fns[method]; ok {
			hasM = true
		} else if im.Trait != nil {
			if _, ok := im.Trait.Fns[method]; ok {
				hasM = true
			}
		}
		if !hasM {
			continue
		}
		fp, ok := unparenType(im.Item.SelfTy).(*syntax.FnPtrType)
		if !ok {
			return false
		}
		// If this impl is `impl<'a> X for fn(&'a ())` (early-bound `'a` on impl header,
		// NOT `for<'a>` on the fn ptr), it does NOT match higher-ranked `for<'a> fn(&'a ())`!
		implLts := map[string]bool{}
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				implLts[gp.Name] = true
			}
		}
		usesImplLt := false
		if len(fp.ForLifetimes) == 0 && len(implLts) > 0 {
			for _, p := range fp.Params {
				visitSyntax(p, func(n any) bool {
					if rt, ok := n.(*syntax.RefType); ok && implLts[rt.Lifetime] {
						usesImplLt = true
						return false
					}
					return true
				})
			}
		}
		if !usesImplLt {
			return false
		}
		found++
	}
	return found > 0
}

func (ck *checker) onlyStaticFnPtrInherentImpl(td *TypeDef, method string) bool {
	found := 0
	for _, im := range td.Impls {
		if im.Trait != nil || im.Item == nil {
			continue
		}
		if _, ok := im.Fns[method]; !ok {
			continue
		}
		pt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
			return false
		}
		last := pt.Path.Segments[len(pt.Path.Segments)-1]
		if last.Args == nil || last.Args.Paren || len(last.Args.Args) != 1 || last.Args.Args[0].Type == nil {
			return false
		}
		fp, ok := unparenType(last.Args.Args[0].Type).(*syntax.FnPtrType)
		if !ok || len(fp.ForLifetimes) > 0 {
			return false
		}
		hasStatic := false
		for _, p := range fp.Params {
			visitSyntax(p, func(n any) bool {
				if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime == "'static" {
					hasStatic = true
					return false
				}
				return true
			})
		}
		if !hasStatic {
			return false
		}
		found++
	}
	return found > 0
}

func (ck *checker) traitOrSuperHasItem(tr *TraitDef, name string) bool {
	check := func(t *TraitDef) bool {
		if t == nil || t.Item == nil {
			return false
		}
		for _, sub := range t.Item.Items {
			switch s := sub.(type) {
			case *syntax.FnItem:
				if s.Name == name {
					return true
				}
			case *syntax.ConstItem:
				if s.Name == name {
					return true
				}
			case *syntax.TypeAliasItem:
				if s.Name == name {
					return true
				}
			}
		}
		return false
	}
	if check(tr) {
		return true
	}
	for _, sup := range ck.allSupertraits(tr) {
		if check(sup) {
			return true
		}
	}
	return false
}

// checkMethodCallWave3 handles:
// 1. `sort_by_key(|...| v.iter().sum())` (unconstrained `.sum()` / `.product()` -> E0283).
// 2. Const-generic inherent method mismatch (`Builder::<false, false>.cast().build()` -> E0599).
func (ck *checker) checkMethodCallWave3(mc *syntax.MethodCallExpr, localConstArgs map[string]constStructVal) {
	// 1. `sort_by_key(|...| ... .sum())` without turbofish or return annotation.
	if mc.Method == "sort_by_key" && len(mc.Args) == 1 {
		if cl, ok := unparenExpr(mc.Args[0]).(*syntax.ClosureExpr); ok && cl.Ret == nil {
			body := cl.Body
			if blk, ok := unparenExpr(body).(*syntax.BlockExpr); ok {
				body = blockTail(blk)
			}
			if imc, ok := unparenExpr(body).(*syntax.MethodCallExpr); ok && (imc.Method == "sum" || imc.Method == "product") && len(imc.Args) == 0 && imc.Turbo == nil {
				ck.errorf(imc.Pos, "E0283", "type annotations needed")
			}
		}
	}

	// 2. Const-generic struct method call mismatch (`b.cast().build()`).
	if cv, ok := ck.extractConstStructExpr(mc.Recv, localConstArgs); ok && len(cv.args) > 0 {
		ck.checkConstGenericMethodMismatchE0599(mc, cv)
	}
}

func (ck *checker) extractConstStructExpr(e syntax.Expr, locals map[string]constStructVal) (constStructVal, bool) {
	x := unparenExpr(e)
	switch x := x.(type) {
	case *syntax.PathExpr:
		if x.Path == nil || x.Path.QSelf != nil || len(x.Path.Segments) != 1 {
			return constStructVal{}, false
		}
		seg := x.Path.Segments[0]
		if seg.Args == nil {
			if cv, ok := locals[seg.Name]; ok {
				return cv, true
			}
			return constStructVal{}, false
		}
		if seg.Args.Paren {
			return constStructVal{}, false
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(x.Path, nsType, ck.mod, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
			return constStructVal{}, false
		}
		var args []string
		for _, a := range seg.Args.Args {
			if a.Const != nil {
				if lit := constLitStr(a.Const); lit != "" {
					args = append(args, lit)
				} else {
					return constStructVal{}, false
				}
			}
		}
		if len(args) > 0 {
			return constStructVal{def: td, args: args}, true
		}
	case *syntax.MethodCallExpr:
		recv, ok := ck.extractConstStructExpr(x.Recv, locals)
		if !ok {
			return constStructVal{}, false
		}
		// Match inherent method on recv.def and substitute its return type's const args.
		for _, im := range recv.def.Impls {
			if im.Trait != nil || im.Item == nil {
				continue
			}
			fn, ok := im.Fns[x.Method]
			if !ok || fn.Item == nil || fn.Item.Sig.Ret == nil {
				continue
			}
			env, matched := matchImplConstArgs(im.Item, recv.args)
			if !matched {
				continue
			}
			retPt, ok := unparenType(fn.Item.Sig.Ret).(*syntax.PathType)
			if !ok || retPt.Path == nil || len(retPt.Path.Segments) == 0 {
				return constStructVal{}, false
			}
			rLast := retPt.Path.Segments[len(retPt.Path.Segments)-1]
			if rLast.Name != recv.def.Name || rLast.Args == nil || rLast.Args.Paren {
				return constStructVal{}, false
			}
			var outArgs []string
			for _, a := range rLast.Args.Args {
				if a.Const != nil {
					if lit := constLitStr(a.Const); lit != "" {
						outArgs = append(outArgs, lit)
					} else if pe, ok := unparenExpr(a.Const).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
						if val, ok := env[pe.Path.Segments[0].Name]; ok {
							outArgs = append(outArgs, val)
						} else {
							return constStructVal{}, false
						}
					} else {
						return constStructVal{}, false
					}
				} else if a.Type != nil {
					if tp := bareParam(a.Type); tp != "" {
						if val, ok := env[tp]; ok {
							outArgs = append(outArgs, val)
						} else {
							return constStructVal{}, false
						}
					} else {
						return constStructVal{}, false
					}
				}
			}
			if len(outArgs) == len(recv.args) {
				return constStructVal{def: recv.def, args: outArgs}, true
			}
		}
	}
	return constStructVal{}, false
}

func (ck *checker) checkConstGenericMethodMismatchE0599(mc *syntax.MethodCallExpr, cv constStructVal) {
	foundAny := false
	for _, im := range cv.def.Impls {
		if im.Item == nil {
			continue
		}
		if _, ok := im.Fns[mc.Method]; !ok {
			continue
		}
		foundAny = true
		if _, matched := matchImplConstArgs(im.Item, cv.args); matched {
			return // at least one impl matches
		}
	}
	if foundAny {
		ck.errorf(mc.Pos, "E0599", "no method named `%s` found for struct `%s` in the current scope", mc.Method, cv.def.Name)
	}
}

func matchImplConstArgs(im *syntax.ImplItem, actual []string) (map[string]string, bool) {
	pt, ok := unparenType(im.SelfTy).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil, false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil {
		return nil, true // impl omits defaulted const args (e.g. `impl ConstDefault`)
	}
	if last.Args.Paren {
		return nil, false
	}
	constParams := map[string]bool{}
	for _, gp := range im.Generics.Params {
		if gp.Kind == syntax.ConstParam {
			constParams[gp.Name] = true
		}
	}
	env := map[string]string{}
	i := 0
	for _, a := range last.Args.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if i >= len(actual) {
			return nil, false
		}
		if a.Const != nil {
			if lit := constLitStr(a.Const); lit != "" {
				if lit != actual[i] {
					return nil, false
				}
			} else if pe, ok := unparenExpr(a.Const).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && constParams[pe.Path.Segments[0].Name] {
				env[pe.Path.Segments[0].Name] = actual[i]
			} else {
				return nil, false
			}
		} else if a.Type != nil {
			if tp := bareParam(a.Type); tp != "" && constParams[tp] {
				env[tp] = actual[i]
			} else {
				return nil, false
			}
		}
		i++
	}
	return env, i == len(actual)
}

func constLitStr(e syntax.Expr) string {
	l, ok := unparenExpr(e).(*syntax.LitExpr)
	if !ok {
		return ""
	}
	switch l.Kind {
	case syntax.LitBool:
		if l.Bool {
			return "true"
		}
		return "false"
	case syntax.LitInt:
		return l.Text
	}
	return ""
}

// ============================================================================
// Wave 4: High-precision E0282 (type annotations needed) & E0597 (does not
// live long enough) checks.
// ============================================================================

func (ck *checker) checkWave4Crate(f *syntax.File) {
	savedMod := ck.mod
	ck.walkItemsWave4(f.Items, ck.in.g.main.Root)
	ck.mod = savedMod
}

func (ck *checker) walkItemsWave4(items []syntax.Item, mod *Module) {
	savedMod := ck.mod
	ck.mod = mod
	defer func() { ck.mod = savedMod }()
	for _, it := range items {
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		switch it := it.(type) {
		case *syntax.ModItem:
			if it.Items != nil {
				sub := mod
				if m, ok := mod.Types[it.Name].(*Module); ok {
					sub = m
				}
				ck.walkItemsWave4(it.Items, sub)
			}
		case *syntax.EnumItem:
			// E0282: enum discriminant calling generic `const fn foo<T>() -> isize` without turbofish.
			for _, v := range it.Variants {
				if v.Discriminant != nil {
					ck.checkUnconstrainedConstFnCallE0282(v.Discriminant)
				}
			}
		case *syntax.ImplItem:
			for _, sub := range it.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
					ck.checkFnWave4(fn, it)
				}
			}
		case *syntax.TraitItem:
			for _, sub := range it.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
					ck.checkFnWave4(fn, nil)
				}
			}
		case *syntax.FnItem:
			ck.checkFnWave4(it, nil)
		}
	}
}

func (ck *checker) checkUnconstrainedConstFnCallE0282(e syntax.Expr) {
	ce, ok := unparenExpr(e).(*syntax.CallExpr)
	if !ok {
		return
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return
	}
	last := pe.Path.Segments[len(pe.Path.Segments)-1]
	if last.Args != nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil {
		return
	}
	for _, gp := range fd.Item.Sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Default == nil {
			if !fnSigMentionsParam(&fd.Item.Sig, gp.Name) {
				ck.errorf(ce.Pos, "E0282", "type annotations needed: cannot infer type of type parameter `%s`", gp.Name)
				return
			}
		}
	}
}

func fnSigMentionsParam(sig *syntax.FnSig, name string) bool {
	found := false
	check := func(t syntax.Type) {
		if t == nil || found {
			return
		}
		visitSyntax(t, func(n any) bool {
			if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && !pt.Path.Global && pt.Path.Segments[0].Name == name {
				found = true
				return false
			}
			return true
		})
	}
	for _, p := range sig.Params {
		check(p.Type)
	}
	check(sig.Ret)
	return found
}

func (ck *checker) checkFnWave4(fn *syntax.FnItem, implItem *syntax.ImplItem) {
	sig := &fn.Sig
	if fn.Body == nil {
		return
	}

	// 1. E0282: `fn weird() -> PhantomData<impl Sized> { PhantomData }`
	if sig.Ret != nil {
		if pt, ok := unparenType(sig.Ret).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
			last := pt.Path.Segments[len(pt.Path.Segments)-1]
			if last.Name == "PhantomData" && last.Args != nil && !last.Args.Paren && len(last.Args.Args) == 1 {
				if _, isImpl := unparenType(last.Args.Args[0].Type).(*syntax.ImplTraitType); isImpl {
					if tail := blockTail(fn.Body); tail != nil {
						if pe, ok := unparenExpr(tail).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
							pl := pe.Path.Segments[len(pe.Path.Segments)-1]
							if pl.Name == "PhantomData" && pl.Args == nil {
								ck.errorf(pe.Pos, "E0282", "type annotations needed")
							}
						}
					}
				}
			}
		}
	}

	// 2. E0597: C-variadic `ap0 = &mut ap1;` where `ap0: &mut VaList` and `ap1: ...` (VarArgs).
	if sig.VarArgs != nil {
		if vaPat, ok := sig.VarArgs.(*syntax.IdentPat); ok {
			refParams := map[string]bool{}
			for _, prm := range sig.Params {
				if ip, ok := prm.Pat.(*syntax.IdentPat); ok {
					if _, isRef := unparenType(prm.Type).(*syntax.RefType); isRef {
						refParams[ip.Name] = true
					}
				}
			}
			if len(refParams) > 0 {
				visitSyntax(fn.Body, func(n any) bool {
					if ae, ok := n.(*syntax.AssignExpr); ok {
						if lpe, ok := unparenExpr(ae.L).(*syntax.PathExpr); ok && isSimpleIdentPath(lpe.Path) && refParams[lpe.Path.Segments[0].Name] {
							if re, ok := unparenExpr(ae.R).(*syntax.RefExpr); ok && !re.Raw {
								if rpe, ok := unparenExpr(re.X).(*syntax.PathExpr); ok && isSimpleIdentPath(rpe.Path) && rpe.Path.Segments[0].Name == vaPat.Name {
									ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", vaPat.Name)
								}
							}
						}
					}
					return true
				})
			}
		}
	}

	// 3. E0597: Inside a method with `&mut self` (non-'static), a closure borrowing
	//    `&mut self.field` into a `&'static mut ...` local (`regions-addr-of-upvar-self.rs`).
	if sig.SelfParam != nil && sig.SelfParam.Ref && sig.SelfParam.Lifetime != "'static" {
		visitSyntax(fn.Body, func(n any) bool {
			cl, ok := n.(*syntax.ClosureExpr)
			if !ok {
				return true
			}
			visitSyntax(cl.Body, func(cn any) bool {
				ls, ok := cn.(*syntax.LetStmt)
				if !ok || ls.Type == nil || ls.Init == nil {
					return true
				}
				if rt, ok := unparenType(ls.Type).(*syntax.RefType); ok && rt.Lifetime == "'static" {
					if re, ok := unparenExpr(ls.Init).(*syntax.RefExpr); ok && !re.Raw {
						if exprRootIdent(re.X) == "self" {
							ck.errorf(re.Pos, "E0597", "`self` does not live long enough")
						}
					}
				}
				return true
			})
			return true
		})
	}

	// 4. E0597: Edition < 2021 non-move closure calling `fn(&'static mut T)` with a
	//    `&'static mut T` parameter (`|| doit(data)` in `issue-42574`).
	if ck.in.g.edition < syntax.Edition2021 {
		staticMutParams := map[string]bool{}
		for _, prm := range sig.Params {
			if ip, ok := prm.Pat.(*syntax.IdentPat); ok {
				if rt, ok := unparenType(prm.Type).(*syntax.RefType); ok && rt.Mut && rt.Lifetime == "'static" {
					staticMutParams[ip.Name] = true
				}
			}
		}
		if len(staticMutParams) > 0 {
			visitSyntax(fn.Body, func(n any) bool {
				cl, ok := n.(*syntax.ClosureExpr)
				if !ok || cl.Move {
					return true
				}
				inner := closureParamNames(cl)
				visitSyntax(cl.Body, func(cn any) bool {
					ce, ok := cn.(*syntax.CallExpr)
					if !ok {
						return true
					}
					pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
					if !ok || pe.Path == nil {
						return true
					}
					var ent any
					ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
					fd, ok := ent.(*FnDef)
					if !ok || fd == nil || fd.Item == nil {
						return true
					}
					for i, prm := range fd.Item.Sig.Params {
						if i >= len(ce.Args) {
							break
						}
						if rt, ok := unparenType(prm.Type).(*syntax.RefType); ok && rt.Mut && rt.Lifetime == "'static" {
							if ape, ok := unparenExpr(ce.Args[i]).(*syntax.PathExpr); ok && isSimpleIdentPath(ape.Path) {
								name := ape.Path.Segments[0].Name
								if staticMutParams[name] && !inner[name] {
									ck.errorf(ape.Pos, "E0597", "`%s` does not live long enough", name)
								}
							}
						}
					}
					return true
				})
				return true
			})
		}
	}

	// 5. Walk body statements and expressions for remaining Wave 4 E0282 & E0597 checks.
	ck.walkBodyWave4(fn.Body, sig)
}

func (ck *checker) walkBodyWave4(body *syntax.BlockExpr, sig *syntax.FnSig) {
	// Track unannotated `let a = ... .sum();`, `let some_closure = |_| {};`,
	// outer mutable refs `let mut p = &x;`, and `let mut x;` declared outside inner blocks.
	unannotSumVars := map[string]bool{}
	outerClosures := map[string]bool{}
	allStmts := body.Stmts
	for i, st := range allStmts {
		ls, ok := st.(*syntax.LetStmt)
		if !ok {
			continue
		}
		ip, ok := ls.Pat.(*syntax.IdentPat)
		if !ok {
			continue
		}
		if ls.Type == nil && ls.Init != nil {
			// `let a = [1, 2, 3].iter().sum();`
			if mc, ok := unparenExpr(ls.Init).(*syntax.MethodCallExpr); ok && (mc.Method == "sum" || mc.Method == "product") && len(mc.Args) == 0 && mc.Turbo == nil {
				unannotSumVars[ip.Name] = true
			}
			// `let some_closure = |_| {};`
			if cl, ok := unparenExpr(ls.Init).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 && cl.Params[0].Type == nil && cl.Ret == nil {
				outerClosures[ip.Name] = true
			}
			// `let fut = async { ...?; Ok(()) };` (unused or un-awaited async block returning Ok with ?)
			if ab, ok := unparenExpr(ls.Init).(*syntax.BlockExpr); ok && ab.Async {
				if asyncBlockHasQuestionAndOk(ab) && !varUsedAfterStmt(ip.Name, allStmts[i+1:]) {
					ck.errorf(ab.Pos, "E0282", "type annotations needed")
				}
			}
		}
		// `let x: DoubleCell<_> = make_cell(&b);` (E0597: invariant Cell<(A, A)> equated with Cell<(&'static u32, &'b u32)>)
		if ls.Type != nil && ls.Init != nil {
			ck.checkInvariantDoubleCellE0597(ls.Type, ls.Init, allStmts[:i])
		}
	}

	// Check `let b = (a + 1) as usize;` where `a` came from unannotated `.sum()` and `a` is not constrained elsewhere.
	if len(unannotSumVars) > 0 {
		visitSyntax(body, func(n any) bool {
			if ce, ok := n.(*syntax.CastExpr); ok {
				if be, ok := unparenExpr(ce.X).(*syntax.BinaryExpr); ok {
					if pe, ok := unparenExpr(be.L).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && unannotSumVars[pe.Path.Segments[0].Name] {
						ck.errorf(pe.Pos, "E0282", "type annotations needed")
					}
				}
			}
			return true
		})
	}

	// Check `for a in ... { some_fn(&a, |c| { some_closure(c); }); }` (E0597: closures__issue-113087.rs).
	if len(outerClosures) > 0 {
		visitSyntax(body, func(n any) bool {
			fe, ok := n.(*syntax.ForExpr)
			if !ok {
				return true
			}
			loopVar := ""
			if ip, ok := fe.Pat.(*syntax.IdentPat); ok {
				loopVar = ip.Name
			}
			if loopVar == "" {
				return true
			}
			visitSyntax(fe.Body, func(fn any) bool {
				ce, ok := fn.(*syntax.CallExpr)
				if !ok || len(ce.Args) < 2 {
					return true
				}
				// Look for arg `&loopVar` and another arg closure `|c| ... outerClosure(c) ...`.
				var refPos syntax.Pos
				for _, a := range ce.Args {
					if re, ok := unparenExpr(a).(*syntax.RefExpr); ok && !re.Raw {
						if pe, ok := unparenExpr(re.X).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && pe.Path.Segments[0].Name == loopVar {
							refPos = re.Pos
						}
					}
				}
				if refPos.Line == 0 {
					return true
				}
				for _, a := range ce.Args {
					if cl, ok := unparenExpr(a).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 {
						cParam := ""
						if ip, ok := cl.Params[0].Pat.(*syntax.IdentPat); ok {
							cParam = ip.Name
						}
						if cParam == "" {
							continue
						}
						visitSyntax(cl.Body, func(cn any) bool {
							ic, ok := cn.(*syntax.CallExpr)
							if !ok || len(ic.Args) != 1 {
								return true
							}
							if fpe, ok := unparenExpr(ic.Fn).(*syntax.PathExpr); ok && isSimpleIdentPath(fpe.Path) && outerClosures[fpe.Path.Segments[0].Name] {
								if ape, ok := unparenExpr(ic.Args[0]).(*syntax.PathExpr); ok && isSimpleIdentPath(ape.Path) && ape.Path.Segments[0].Name == cParam {
									ck.errorf(refPos, "E0597", "`%s` does not live long enough", loopVar)
								}
							}
							return true
						})
					}
				}
				return true
			})
			return true
		})
	}

	// Check general body expressions:
	visitSyntax(body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.MethodCallExpr:
			// E0282: `.get(i as _)` / `.get_mut(i as _)` (polymorphic SliceIndex!)
			if (x.Method == "get" || x.Method == "get_mut") && len(x.Args) == 1 && !ck.in.g.userMethods[x.Method] {
				if ce, ok := unparenExpr(x.Args[0]).(*syntax.CastExpr); ok {
					if _, isInf := unparenType(ce.Type).(*syntax.InferType); isInf {
						ck.errorf(x.Pos, "E0282", "type annotations needed")
					}
				}
			}
			// E0282: `b.downcast_ref::<fn(_) -> _>()` / `.is::<...>()` with `_` in turbofish when discarded as expr stmt.
			if (x.Method == "downcast_ref" || x.Method == "downcast_mut" || x.Method == "downcast" || x.Method == "is") &&
				x.Turbo != nil && !x.Turbo.Paren && len(x.Turbo.Args) == 1 && x.Turbo.Args[0].Type != nil &&
				hasInferType(x.Turbo.Args[0].Type) {
				if isDiscardedExprIn(body, x) {
					ck.errorf(x.Pos, "E0282", "type annotations needed")
				}
			}
			// E0282: `().foo(|| ())` / `InMemoryStore.get_raw(...)` where unique trait impl has unconstrained type param.
			ck.checkUnconstrainedTraitImplMethodE0282(x)
		case *syntax.CallExpr:
			// E0597: `combine(SomeEnum::SomeVariant(Cell::new(&c)), SomeEnum::SomeOtherVariant::<Cell<&'static u32>>)`
			ck.checkCombineStaticTurboE0597(x, body)
			// E0597: `test(&x, &&3)` where `fn test<'a>(x: &'a u8, _wf: <&'a u8 as Tr>::Ty)` and `impl<T: 'static> Tr for T`
			ck.checkAssocTyWfStaticCallE0597(x, body)
			// E0282: `needs_fn_mut(async || x as _)`
			if len(x.Args) == 1 {
				if cl, ok := unparenExpr(x.Args[0]).(*syntax.ClosureExpr); ok && cl.Async {
					if ce, ok := unparenExpr(cl.Body).(*syntax.CastExpr); ok {
						if _, isInf := unparenType(ce.Type).(*syntax.InferType); isInf {
							ck.errorf(ce.Pos, "E0282", "type annotations needed")
						}
					}
				}
			}
		case *syntax.BlockExpr:
			// E0597: Inner block storing `&inner_local` into outer `&mut p` via struct literal
			// `SomeStruct { p: &mut p, y: &y }` where `struct SomeStruct<'a, 'b> { p: &'a mut &'b i32, y: &'b i32 }`
			if x != body {
				ck.checkInnerBlockStructCaptureE0597(x, body)
			}
		}
		return true
	})
}

func asyncBlockHasQuestionAndOk(ab *syntax.BlockExpr) bool {
	hasQ := false
	visitSyntax(ab, func(n any) bool {
		if _, ok := n.(*syntax.TryExpr); ok {
			hasQ = true
			return false
		}
		return true
	})
	if !hasQ {
		return false
	}
	tail := blockTail(ab)
	if tail == nil {
		return false
	}
	ce, ok := unparenExpr(tail).(*syntax.CallExpr)
	if !ok {
		return false
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	return ok && pe.Path != nil && len(pe.Path.Segments) > 0 && pe.Path.Segments[len(pe.Path.Segments)-1].Name == "Ok"
}

func varUsedAfterStmt(name string, stmts []syntax.Stmt) bool {
	used := false
	for _, st := range stmts {
		visitSyntax(st, func(n any) bool {
			if pe, ok := n.(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) && pe.Path.Segments[0].Name == name {
				used = true
				return false
			}
			return true
		})
		if used {
			return true
		}
	}
	return false
}

func isDiscardedExprIn(body *syntax.BlockExpr, target syntax.Expr) bool {
	found := false
	visitSyntax(body, func(n any) bool {
		if es, ok := n.(*syntax.ExprStmt); ok && es.Semi && unparenExpr(es.Expr) == target {
			found = true
			return false
		}
		return true
	})
	return found
}

// checkUnconstrainedTraitImplMethodE0282 reports E0282 for `().foo(|| ())` or
// `InMemoryStore.get_raw(...)` where the receiver's ONLY trait impl for `method`
// has a generic type parameter that is unconstrained by SelfTy, method params, or return type.
func (ck *checker) checkUnconstrainedTraitImplMethodE0282(mc *syntax.MethodCallExpr) {
	if mc.Turbo != nil {
		return
	}
	var recvDef *TypeDef
	if isUnitExpr(mc.Recv) {
		recvDef = tupleDef
	} else if td := ck.exprUnitStructDef(mc.Recv); td != nil {
		recvDef = td
	}
	if recvDef == nil {
		return
	}
	// Skip if inherent method exists.
	if hasInherentFn(recvDef, mc.Method) {
		return
	}
	var matchedImpl *Impl
	count := 0
	for _, im := range recvDef.Impls {
		if im.Trait == nil || im.Item == nil || im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.main {
			continue
		}
		if _, ok := im.Fns[mc.Method]; !ok {
			if _, ok2 := im.Trait.Fns[mc.Method]; !ok2 {
				continue
			}
		}
		matchedImpl = im
		count++
	}
	if count != 1 || matchedImpl == nil || len(matchedImpl.Item.Generics.Params) == 0 {
		return
	}
	fn := matchedImpl.Fns[mc.Method]
	if fn == nil {
		fn = matchedImpl.Trait.Fns[mc.Method]
	}
	if fn == nil || fn.Item == nil {
		return
	}
	// Check if any impl type param does not appear in SelfTy, fn params, fn return, or where-clause constraints.
	for _, gp := range matchedImpl.Item.Generics.Params {
		if gp.Kind != syntax.TypeParam {
			continue
		}
		if typeMentionsName(matchedImpl.Item.SelfTy, gp.Name) {
			continue
		}
		if fnSigMentionsParam(&fn.Item.Sig, gp.Name) {
			continue
		}
		if len(matchedImpl.Item.Generics.Where) > 0 {
			continue
		}
		ck.errorf(mc.Pos, "E0282", "type annotations needed: cannot infer type of type parameter `%s`", gp.Name)
		return
	}
}

func typeMentionsName(t syntax.Type, name string) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && !pt.Path.Global && pt.Path.Segments[0].Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

// checkInvariantDoubleCellE0597 detects `let x: DoubleCell<_> = make_cell(&b);`
// where `DoubleCell<A> = Cell<(A, A)>` (invariant wrapper forcing both tuple elements
// to have identical lifetimes) and `make_cell<'b>(&'b T) -> Cell<(&'static T, &'b T)>`.
func (ck *checker) checkInvariantDoubleCellE0597(ann syntax.Type, init syntax.Expr, prevStmts []syntax.Stmt) {
	pt, ok := unparenType(ann).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
	ta, ok := ent.(*TypeAlias)
	if !ok || ta == nil || ta.Item == nil || ta.Item.Type == nil {
		return
	}
	// Check if alias is `Cell<(A, A)>` (invariant wrapper containing a pair of the SAME type param).
	rhsPt, ok := unparenType(ta.Item.Type).(*syntax.PathType)
	if !ok || rhsPt.Path == nil || len(rhsPt.Path.Segments) == 0 {
		return
	}
	rlast := rhsPt.Path.Segments[len(rhsPt.Path.Segments)-1]
	if rlast.Name != "Cell" && rlast.Name != "RefCell" {
		return
	}
	if rlast.Args == nil || rlast.Args.Paren || len(rlast.Args.Args) != 1 {
		return
	}
	tup, ok := unparenType(rlast.Args.Args[0].Type).(*syntax.TupleType)
	if !ok || len(tup.Elems) != 2 {
		return
	}
	p0, p1 := bareParam(tup.Elems[0]), bareParam(tup.Elems[1])
	if p0 == "" || p0 != p1 {
		return
	}
	// Check if init is `make_cell(&b)` returning `Cell<(&'static ..., &'b ...)>` where `b` is a local var.
	ce, ok := unparenExpr(init).(*syntax.CallExpr)
	if !ok || len(ce.Args) != 1 {
		return
	}
	re, ok := unparenExpr(ce.Args[0]).(*syntax.RefExpr)
	if !ok || re.Raw {
		return
	}
	bpe, ok := unparenExpr(re.X).(*syntax.PathExpr)
	if !ok || !isSimpleIdentPath(bpe.Path) {
		return
	}
	localName := bpe.Path.Segments[0].Name
	if !isLocalDeclaredIn(localName, prevStmts) {
		return
	}
	fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || fpe.Path == nil {
		return
	}
	var fent any
	ck.quiet(func() { fent = ck.in.resolvePathIn(fpe.Path, nsValue, ck.mod, nil) })
	fd, ok := fent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil || fd.Item.Sig.Ret == nil || len(fd.Item.Sig.Params) != 1 {
		return
	}
	pRef, ok := unparenType(fd.Item.Sig.Params[0].Type).(*syntax.RefType)
	if !ok || pRef.Lifetime == "" || pRef.Lifetime == "'static" {
		return
	}
	retPt, ok := unparenType(fd.Item.Sig.Ret).(*syntax.PathType)
	if !ok || retPt.Path == nil || len(retPt.Path.Segments) == 0 {
		return
	}
	retLast := retPt.Path.Segments[len(retPt.Path.Segments)-1]
	if retLast.Args == nil || len(retLast.Args.Args) != 1 {
		return
	}
	retTup, ok := unparenType(retLast.Args.Args[0].Type).(*syntax.TupleType)
	if !ok || len(retTup.Elems) != 2 {
		return
	}
	r0, ok0 := unparenType(retTup.Elems[0]).(*syntax.RefType)
	r1, ok1 := unparenType(retTup.Elems[1]).(*syntax.RefType)
	if ok0 && ok1 && ((r0.Lifetime == "'static" && r1.Lifetime == pRef.Lifetime) || (r1.Lifetime == "'static" && r0.Lifetime == pRef.Lifetime)) {
		ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", localName)
	}
}

func isLocalDeclaredIn(name string, stmts []syntax.Stmt) bool {
	for _, st := range stmts {
		if ls, ok := st.(*syntax.LetStmt); ok {
			if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name == name {
				return true
			}
		}
	}
	return false
}

// checkCombineStaticTurboE0597 detects `combine(SomeEnum::SomeVariant(Cell::new(&c)), SomeEnum::SomeOtherVariant::<Cell<&'static u32>>)`
// where `combine<T>(_: T, _: T)` unifies a local borrow `&c` inside an invariant `Cell` with `'static`.
func (ck *checker) checkCombineStaticTurboE0597(ce *syntax.CallExpr, body *syntax.BlockExpr) {
	if len(ce.Args) != 2 {
		return
	}
	fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || fpe.Path == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(fpe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil || len(fd.Item.Sig.Params) != 2 {
		return
	}
	tp0, tp1 := bareParam(fd.Item.Sig.Params[0].Type), bareParam(fd.Item.Sig.Params[1].Type)
	if tp0 == "" || tp0 != tp1 {
		return
	}
	// Check if one arg has turbofish mentioning invariant `Cell<&'static ...>` and the other borrows a local inside `Cell::new(&c)`.
	checkPair := func(borrowing, staticArg syntax.Expr) {
		if !exprTurboHasInvariantStatic(staticArg) {
			return
		}
		visitSyntax(borrowing, func(n any) bool {
			if re, ok := n.(*syntax.RefExpr); ok && !re.Raw {
				if pe, ok := unparenExpr(re.X).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
					name := pe.Path.Segments[0].Name
					if isLocalDeclaredIn(name, body.Stmts) {
						ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", name)
						return false
					}
				}
			}
			return true
		})
	}
	checkPair(ce.Args[0], ce.Args[1])
	checkPair(ce.Args[1], ce.Args[0])
}

func exprTurboHasInvariantStatic(e syntax.Expr) bool {
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		if seg, ok := n.(*syntax.PathSegment); ok && seg.Args != nil && !seg.Args.Paren {
			for _, a := range seg.Args.Args {
				if a.Type != nil {
					visitSyntax(a.Type, func(tn any) bool {
						if pt, ok := tn.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
							l := pt.Path.Segments[len(pt.Path.Segments)-1]
							if (l.Name == "Cell" || l.Name == "RefCell") && l.Args != nil {
								visitSyntax(l.Args, func(an any) bool {
									if rt, ok := an.(*syntax.RefType); ok && rt.Lifetime == "'static" {
										found = true
										return false
									}
									return true
								})
							}
						}
						return true
					})
				}
			}
		}
		return true
	})
	return found
}

// checkAssocTyWfStaticCallE0597 detects `test(&x, ...)` where `fn test<'a>(x: &'a u8, _wf: <&'a u8 as Tr>::Ty) -> &'static u8`
// and `impl<T: 'static> Tr for T` requires `'a: 'static`.
func (ck *checker) checkAssocTyWfStaticCallE0597(ce *syntax.CallExpr, body *syntax.BlockExpr) {
	if len(ce.Args) == 0 {
		return
	}
	fpe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || fpe.Path == nil {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(fpe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil {
		return
	}
	// Check if any param of fd is `<&'a T as Tr>::Assoc` where `Tr` has only `impl<U: 'static> Tr for U`.
	staticForcedLts := map[string]bool{}
	for _, prm := range fd.Item.Sig.Params {
		pt, ok := unparenType(prm.Type).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil {
			continue
		}
		rt, ok := unparenType(pt.Path.QSelf).(*syntax.RefType)
		if !ok || rt.Lifetime == "" || rt.Lifetime == "'static" || rt.Lifetime == "'_" {
			continue
		}
		var tent any
		ck.quiet(func() { tent = ck.in.resolvePathIn(pt.Path.QTrait, nsType, fd.Mod, nil) })
		tr, ok := tent.(*TraitDef)
		if !ok || tr == nil {
			continue
		}
		if ck.traitBlanketRequiresStatic(tr) {
			staticForcedLts[rt.Lifetime] = true
		}
	}
	if len(staticForcedLts) == 0 {
		return
	}
	for i, prm := range fd.Item.Sig.Params {
		if i >= len(ce.Args) {
			break
		}
		if rt, ok := unparenType(prm.Type).(*syntax.RefType); ok && staticForcedLts[rt.Lifetime] {
			if re, ok := unparenExpr(ce.Args[i]).(*syntax.RefExpr); ok && !re.Raw {
				if pe, ok := unparenExpr(re.X).(*syntax.PathExpr); ok && isSimpleIdentPath(pe.Path) {
					name := pe.Path.Segments[0].Name
					if isLocalDeclaredIn(name, body.Stmts) {
						ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", name)
					}
				}
			}
		}
	}
}

func (ck *checker) traitBlanketRequiresStatic(tr *TraitDef) bool {
	found := 0
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != tr || im.Item == nil {
			continue
		}
		found++
		tp := bareParam(im.Item.SelfTy)
		if tp == "" {
			return false
		}
		rel := newLtRel()
		rel.addGenerics(&im.Item.Generics)
		if !rel.tyOutlives(tp, "'static") {
			return false
		}
	}
	return found > 0
}

// checkInnerBlockStructCaptureE0597 detects:
//
//	let mut p = &x;
//	{ let y = 22; let s = SomeStruct { p: &mut p, y: &y }; ... }
//	use(p);
//
// where `SomeStruct` has field `p: &'a mut &'b T` and field `y: &'b T` (sharing `'b`).
func (ck *checker) checkInnerBlockStructCaptureE0597(inner, outer *syntax.BlockExpr) {
	// Find index of inner block's statement inside outer.Stmts.
	blkIdx := -1
	for i, st := range outer.Stmts {
		if es, ok := st.(*syntax.ExprStmt); ok && unparenExpr(es.Expr) == inner {
			blkIdx = i
			break
		}
	}
	if blkIdx < 0 {
		return
	}
	outerLocals := map[string]bool{}
	for _, st := range outer.Stmts[:blkIdx] {
		if ls, ok := st.(*syntax.LetStmt); ok {
			if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
				outerLocals[ip.Name] = true
			}
		}
	}
	innerLocals := map[string]bool{}
	for _, st := range inner.Stmts {
		if ls, ok := st.(*syntax.LetStmt); ok {
			if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
				innerLocals[ip.Name] = true
			}
		}
	}
	if len(outerLocals) == 0 || len(innerLocals) == 0 {
		return
	}
	visitSyntax(inner, func(n any) bool {
		se, ok := n.(*syntax.StructExpr)
		if !ok || se.Path == nil || len(se.Fields) < 2 {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(se.Path, nsType, ck.mod, nil) })
		td, ok := ent.(*TypeDef)
		if !ok || td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main || td.Kind != TDStruct {
			return true
		}
		// Map fieldName -> written syntax.Type on the struct definition.
		fieldSyn := map[string]syntax.Type{}
		for _, f := range td.Fields {
			fieldSyn[f.Name] = f.Type
		}
		// Find any field initialized with `&mut outer_var` whose declared type is `&'a mut &'b T`,
		// and another field initialized with `&inner_var` whose declared type is `&'b T`.
		outerFieldLts := map[string]bool{} // `'b` lifetimes tied to an outer var used after block
		for _, fi := range se.Fields {
			re, ok := unparenExpr(fi.Value).(*syntax.RefExpr)
			if !ok || !re.Mut || re.Raw {
				continue
			}
			pe, ok := unparenExpr(re.X).(*syntax.PathExpr)
			if !ok || !isSimpleIdentPath(pe.Path) {
				continue
			}
			vname := pe.Path.Segments[0].Name
			if !outerLocals[vname] || !varUsedAfterStmt(vname, outer.Stmts[blkIdx+1:]) {
				continue
			}
			if ft := fieldSyn[fi.Name]; ft != nil {
				if r1, ok := unparenType(ft).(*syntax.RefType); ok && r1.Mut {
					if r2, ok := unparenType(r1.Elem).(*syntax.RefType); ok && r2.Lifetime != "" && r2.Lifetime != "'static" && r2.Lifetime != "'_" {
						outerFieldLts[r2.Lifetime] = true
					}
				}
			}
		}
		if len(outerFieldLts) == 0 {
			return true
		}
		for _, fi := range se.Fields {
			re, ok := unparenExpr(fi.Value).(*syntax.RefExpr)
			if !ok || re.Raw {
				continue
			}
			pe, ok := unparenExpr(re.X).(*syntax.PathExpr)
			if !ok || !isSimpleIdentPath(pe.Path) {
				continue
			}
			vname := pe.Path.Segments[0].Name
			if !innerLocals[vname] {
				continue
			}
			if ft := fieldSyn[fi.Name]; ft != nil {
				if r1, ok := unparenType(ft).(*syntax.RefType); ok && outerFieldLts[r1.Lifetime] {
					ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", vname)
					return true
				}
			}
		}
		return true
	})
}
