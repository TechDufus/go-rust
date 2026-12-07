package interp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Static checks on generic argument counts (E0107) and elided lifetimes
// (E0106). Both only judge items of the user crate, whose declarations are
// fully known; anything the checker cannot see through is accepted.

// adtGenerics returns the generic parameters declared by a user ADT, trait
// or function item, or nil with ok false for other definitions.
func declGenerics(it syntax.Item) (*syntax.Generics, bool) {
	switch it := it.(type) {
	case *syntax.StructItem:
		return &it.Generics, true
	case *syntax.EnumItem:
		return &it.Generics, true
	case *syntax.TraitItem:
		return &it.Generics, true
	case *syntax.FnItem:
		return &it.Sig.Generics, true
	}
	return nil, false
}

// genericCounts counts a declaration's type and const parameters, those
// without a default, and its lifetime parameters.
func genericCounts(g *syntax.Generics) (params, required, lifetimes int) {
	for _, p := range g.Params {
		switch p.Kind {
		case syntax.LifetimeParam:
			lifetimes++
		case syntax.TypeParam:
			params++
			if p.Default == nil {
				required++
			}
		case syntax.ConstParam:
			params++
			if p.ConstDefault == nil {
				required++
			}
		}
	}
	return
}

// suppliedArgs counts the type and const arguments of a generic argument
// list (associated item bindings and lifetimes excluded).
func suppliedArgs(a *syntax.GenericArgs) int {
	if a == nil || a.Paren {
		return 0
	}
	n := 0
	for _, g := range a.Args {
		if g.AssocName == "" && (g.Type != nil || g.Const != nil) {
			n++
		}
	}
	return n
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// userDecl resolves a type or trait path to a user-crate declaration: its
// kind word for messages, its name and generics.
func (ck *checker) userDecl(path *syntax.Path) (kind, name string, g *syntax.Generics) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	if len(path.Segments) == 1 && !path.Global && (ck.isGeneric(path.Segments[0].Name) || path.Segments[0].Name == "Self") {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, ck.mod, nil) })
	switch d := ent.(type) {
	case *TypeDef:
		if d.Mod == nil || d.Mod.Crate != ck.in.g.main || d.Item == nil {
			return
		}
		if gg, ok := declGenerics(d.Item); ok {
			return kindWord(d), d.Name, gg
		}
	case *TraitDef:
		if d.Mod == nil || d.Mod.Crate != ck.in.g.main || d.Item == nil {
			return
		}
		return "trait", d.Name, &d.Item.Generics
	case *TypeAlias:
		if d.Mod == nil || d.Mod.Crate != ck.in.g.main || d.Item == nil {
			return
		}
		return "type alias", d.Name, &d.Item.Generics
	}
	return
}

// stdGenerics is the generic parameter list of a std type or trait as std
// declares it (allocator and `Rhs` parameters included): gorust's own std
// declarations differ, so arity is judged from this table.
type stdGenerics struct {
	kind             string
	params, required int
	lifetimes        int
}

var stdGenericCounts = map[string]stdGenerics{
	"type:Vec": {"struct", 2, 1, 0}, "type:VecDeque": {"struct", 2, 1, 0},
	"type:Box": {"struct", 2, 1, 0}, "type:Rc": {"struct", 2, 1, 0},
	"type:Arc": {"struct", 2, 1, 0}, "type:String": {"struct", 0, 0, 0},
	"type:Cell": {"struct", 1, 1, 0}, "type:RefCell": {"struct", 1, 1, 0},
	"type:Mutex": {"struct", 1, 1, 0}, "type:RwLock": {"struct", 1, 1, 0},
	"type:Option": {"enum", 1, 1, 0}, "type:Result": {"enum", 2, 2, 0},
	"type:HashMap": {"struct", 4, 2, 0}, "type:HashSet": {"struct", 3, 1, 0},
	"type:BTreeMap": {"struct", 3, 2, 0}, "type:BTreeSet": {"struct", 2, 1, 0},
	"type:BinaryHeap": {"struct", 2, 1, 0},
	"trait:Copy":      {"trait", 0, 0, 0}, "trait:Clone": {"trait", 0, 0, 0},
	"trait:Sized": {"trait", 0, 0, 0}, "trait:Send": {"trait", 0, 0, 0},
	"trait:Sync": {"trait", 0, 0, 0}, "trait:Default": {"trait", 0, 0, 0},
	"trait:Debug": {"trait", 0, 0, 0}, "trait:Display": {"trait", 0, 0, 0},
	"trait:Eq": {"trait", 0, 0, 0}, "trait:Ord": {"trait", 0, 0, 0},
	"trait:Hash": {"trait", 0, 0, 0}, "trait:Drop": {"trait", 0, 0, 0},
	"trait:Iterator": {"trait", 0, 0, 0}, "trait:IntoIterator": {"trait", 0, 0, 0},
	"trait:PartialEq": {"trait", 1, 0, 0}, "trait:PartialOrd": {"trait", 1, 0, 0},
	"trait:From": {"trait", 1, 1, 0}, "trait:Into": {"trait", 1, 1, 0},
	"trait:AsRef": {"trait", 1, 1, 0}, "trait:AsMut": {"trait", 1, 1, 0},
	"trait:Fn": {"trait", 1, 1, 0}, "trait:FnMut": {"trait", 1, 1, 0}, "trait:FnOnce": {"trait", 1, 1, 0},
}

// stdDecl resolves a type or trait path to a std declaration listed in
// stdGenericCounts.
func (ck *checker) stdDecl(path *syntax.Path) (name string, sg stdGenerics, ok bool) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	if len(path.Segments) == 1 && !path.Global && (ck.isGeneric(path.Segments[0].Name) || path.Segments[0].Name == "Self") {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, ck.mod, nil) })
	var key string
	switch d := ent.(type) {
	case *TypeDef:
		if d.Mod != nil && d.Mod.Crate != ck.in.g.std {
			return
		}
		name, key = d.Name, "type:"+d.Name
	case *TraitDef:
		if d.Mod == nil || d.Mod.Crate != ck.in.g.std {
			return
		}
		name, key = d.Name, "trait:"+d.Name
	default:
		return
	}
	sg, ok = stdGenericCounts[key]
	return
}

// checkTypeArgCount reports E0107 for a type or trait path naming a user
// declaration, a GAT projection, a trait associated-type binding, or a std
// declaration listed in stdGenericCounts, with the wrong number of generic
// or lifetime arguments.
func (ck *checker) checkTypeArgCount(path *syntax.Path) {
	if path == nil || len(path.Segments) == 0 {
		return
	}
	// Check GAT argument counts on projections (`<T as Tr>::Assoc<...>`,
	// `Self::Assoc`, `<Self>::Assoc<...>`).
	if ck.checkGATProjectionArgs(path) {
		return
	}
	var params, required, lifetimes int
	if path.QSelf == nil && !path.Global && len(path.Segments) == 1 && ck.deadImport(path.Segments[0].Name) {
		return // `use missing::Result;`: rustc reports only the import
	}
	kind, name, g := ck.userDecl(path)
	if g != nil {
		params, required, lifetimes = genericCounts(g)
	} else if n, sg, ok := ck.stdDecl(path); ok {
		kind, name = sg.kind, n
		params, required, lifetimes = sg.params, sg.required, sg.lifetimes
	} else {
		return
	}
	args := path.Segments[len(path.Segments)-1].Args
	if kind == "trait" {
		ck.checkGATAssocBindings(path, args)
		if args != nil && args.Paren {
			return
		}
	} else if args != nil && args.Paren {
		ck.errorf(path.Pos, "E0214", "parenthesized type parameters may only be used with a `Fn` trait")
		return
	}
	got := suppliedArgs(args)
	if lts := suppliedLifetimes(args); lts > lifetimes || lts > 0 && lts < lifetimes {
		ck.errorf(path.Pos, "E0107", "%s takes %s but %s supplied", kind, plural(lifetimes, "lifetime argument"), strings.Replace(suppliedWord(lts), "generic", "lifetime", 1))
		return
	}
	atMost := ""
	if params > required {
		atMost = "at most "
	}
	switch {
	case got == 0 && required > 0 && (args == nil || !args.Paren):
		ck.errorf(path.Pos, "E0107", "missing generics for %s `%s`", kind, name)
	case got > params:
		ck.errorf(path.Pos, "E0107", "%s takes %s%s but %s supplied", kind, atMost, plural(params, "generic argument"), suppliedWord(got))
	case got < required:
		atLeast := ""
		if params > required {
			atLeast = "at least "
		}
		ck.errorf(path.Pos, "E0107", "%s takes %s%s but %s supplied", kind, atLeast, plural(required, "generic argument"), suppliedWord(got))
	}
}

// findTraitAssocType looks up associated type `name` in user trait td or its
// user supertraits.
func (ck *checker) findTraitAssocType(td *TraitDef, name string, seen map[*TraitDef]bool) (*TraitDef, *syntax.TypeAliasItem) {
	if td == nil || seen[td] || td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return nil, nil
	}
	seen[td] = true
	for _, sub := range td.Item.Items {
		if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == name {
			return td, ta
		}
	}
	for _, b := range directSuperBounds(td.Item) {
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		if owner, ta := ck.findTraitAssocType(st, name, seen); ta != nil {
			return owner, ta
		}
	}
	return nil, nil
}

// checkGATArgs checks generic and lifetime argument counts for a GAT reference.
// Unlike regular ADTs, GAT lifetime arguments cannot be implicitly elided (an
// explicit `'_` is required).
func (ck *checker) checkGATArgs(owner *TraitDef, ta *syntax.TypeAliasItem, args *syntax.GenericArgs, pos syntax.Pos, requireAll bool) {
	if ta == nil || pos.Line == 0 {
		return
	}
	if args != nil && args.Paren {
		return
	}
	params, required, lifetimes := genericCounts(&ta.Generics)
	got := suppliedArgs(args)
	lts := suppliedLifetimes(args)
	if lts > lifetimes || (lts > 0 && lts < lifetimes) || (requireAll && lts == 0 && lifetimes > 0) {
		if lts == 0 && got == 0 && (args == nil || len(args.Args) == 0) {
			ck.errorf(pos, "E0107", "missing generics for associated type `%s::%s`", owner.Name, ta.Name)
		} else {
			ck.errorf(pos, "E0107", "associated type takes %s but %s supplied", plural(lifetimes, "lifetime argument"), strings.Replace(suppliedWord(lts), "generic", "lifetime", 1))
		}
		return
	}
	atMost := ""
	if params > required {
		atMost = "at most "
	}
	switch {
	case requireAll && got == 0 && required > 0 && lts == 0:
		ck.errorf(pos, "E0107", "missing generics for associated type `%s::%s`", owner.Name, ta.Name)
	case got > params:
		ck.errorf(pos, "E0107", "associated type takes %s%s but %s supplied", atMost, plural(params, "generic argument"), suppliedWord(got))
	case requireAll && got < required:
		atLeast := ""
		if params > required {
			atLeast = "at least "
		}
		ck.errorf(pos, "E0107", "associated type takes %s%s but %s supplied", atLeast, plural(required, "generic argument"), suppliedWord(got))
	}
}

// checkGATAssocBindings checks GAT argument counts in trait associated-type
// bindings such as `W: SomeTrait<Wrapped = W>` or `impl TestMut<Output = ...>`.
func (ck *checker) checkGATAssocBindings(path *syntax.Path, args *syntax.GenericArgs) {
	if args == nil || args.Paren {
		return
	}
	var tr *TraitDef
	ck.quiet(func() { tr, _ = ck.in.resolvePathIn(path, nsType, ck.mod, nil).(*TraitDef) })
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Item == nil {
		return
	}
	for _, g := range args.Args {
		if g.AssocName == "" || (g.Type == nil && len(g.AssocBound) == 0) {
			continue
		}
		owner, ta := ck.findTraitAssocType(tr, g.AssocName, map[*TraitDef]bool{})
		if ta == nil {
			continue
		}
		pos := g.AssocPos
		if pos.Line == 0 {
			pos = path.Pos
		}
		ck.checkGATArgs(owner, ta, g.AssocArgs, pos, true)
	}
}

// checkGATProjectionArgs checks GAT argument counts on `<T as Tr>::Assoc<...>`,
// `Self::Assoc`, and `<Self>::Assoc<...>` in type positions.
func (ck *checker) checkGATProjectionArgs(path *syntax.Path) bool {
	if path.QSelf != nil {
		if len(path.Segments) != 1 {
			return false
		}
		seg := path.Segments[0]
		pos := seg.Pos
		if pos.Line == 0 {
			pos = path.Pos
		}
		if path.QTrait != nil {
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(path.QTrait, nsType, ck.mod, nil).(*TraitDef) })
			if owner, ta := ck.findTraitAssocType(tr, seg.Name, map[*TraitDef]bool{}); ta != nil {
				ck.checkGATArgs(owner, ta, seg.Args, pos, true)
			}
			return true
		}
		if isBareSelfType(path.QSelf) && ck.scopeTrait != nil {
			if owner, ta := ck.findTraitAssocType(ck.scopeTrait, seg.Name, map[*TraitDef]bool{}); ta != nil {
				ck.checkGATArgs(owner, ta, seg.Args, pos, true)
			}
			return true
		}
		return false
	}
	if !path.Global && len(path.Segments) == 2 && path.Segments[0].Name == "Self" && ck.scopeTrait != nil {
		seg := path.Segments[1]
		if owner, ta := ck.findTraitAssocType(ck.scopeTrait, seg.Name, map[*TraitDef]bool{}); ta != nil {
			pos := seg.Pos
			if pos.Line == 0 {
				pos = path.Pos
			}
			ck.checkGATArgs(owner, ta, seg.Args, pos, true)
			return true
		}
	}
	return false
}

// checkStructAssocArgs checks explicit generic arguments on a struct-literal
// path naming a type parameter's associated type (e.g. `T::A::<u8> {}`).
func (ck *checker) checkStructAssocArgs(path *syntax.Path) {
	if path == nil || path.QSelf != nil || path.Global || len(path.Segments) != 2 {
		return
	}
	seg0, seg1 := path.Segments[0], path.Segments[1]
	if seg1.Args == nil || seg1.Args.Paren {
		return
	}
	if !ck.isGeneric(seg0.Name) {
		return
	}
	for _, g := range ck.genericDecls {
		if !isTypeParam(g, seg0.Name) {
			continue
		}
		for _, b := range paramBounds(g, seg0.Name) {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if owner, ta := ck.findTraitAssocType(tr, seg1.Name, map[*TraitDef]bool{}); ta != nil {
				pos := seg1.Pos
				if pos.Line == 0 {
					pos = path.Pos
				}
				ck.checkGATArgs(owner, ta, seg1.Args, pos, false)
				return
			}
		}
	}
}

// deadImport reports whether name, looked up as a type in the current
// scope, is bound by a `use` whose path resolves to nothing (E0432): rustc
// treats such a name as an error type, not as the prelude's of that name.
func (ck *checker) deadImport(name string) bool {
	for scope := ck.mod; scope != nil; scope = scope.Parent {
		if e, ok := scope.Types[name]; ok {
			ir, isImport := e.(*importRef)
			if !isImport {
				return false
			}
			for _, ns := range []int{nsType, nsValue, nsMacro} {
				var r any
				ck.quiet(func() { r = ck.in.resolveImport(ir, ns) })
				if r != nil {
					return false
				}
			}
			return true
		}
		if !scope.isBlock {
			break
		}
	}
	return false
}

// suppliedLifetimes counts the lifetime arguments of a generic argument list.
func suppliedLifetimes(a *syntax.GenericArgs) int {
	if a == nil || a.Paren {
		return 0
	}
	n := 0
	for _, g := range a.Args {
		if g.Lifetime != "" && g.AssocName == "" {
			n++
		}
	}
	return n
}

func suppliedWord(n int) string {
	if n == 1 {
		return "1 generic argument was"
	}
	return fmt.Sprintf("%d generic arguments were", n)
}

// checkFnTurbofish reports E0107 for a turbofish on a user function or
// associated function with the wrong number of generic arguments
// (`foo::<i32>()` on a non-generic fn, `S::f::<u8>()`). `impl Trait`
// parameters are not counted: explicit arguments bind the declared ones.
func (ck *checker) checkFnTurbofish(path *syntax.Path, fd *FnDef) {
	if fd == nil || fd.Mod == nil || fd.Mod.Crate != ck.in.g.main || fd.Item == nil {
		return
	}
	kind := "function"
	if fd.Impl != nil || fd.Trait != nil {
		kind = "associated function"
		if fd.Item.Sig.SelfParam != nil {
			kind = "method"
		}
	}
	last := path.Segments[len(path.Segments)-1]
	pos := last.Pos // rustc points at the function's own segment
	if pos.Line == 0 {
		pos = path.Pos
	}
	ck.turbofishCount(last.Args, fd, kind, pos)
}

// valuePathTypeArgs checks the generic arguments written on the type
// segment of a value path (`Foo::<isize, u8, bool>::new()`,
// `L::<'static>(..)`) like those of a type path. A type segment without
// arguments is left to inference.
func (ck *checker) valuePathTypeArgs(path *syntax.Path, ent any) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	segs := path.Segments
	n := len(segs)
	if n >= 2 && segs[n-2].Args != nil && !segs[n-2].Args.Paren {
		prefix := &syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:n-1]}
		if suppliedArgs(segs[n-2].Args) == 0 && suppliedLifetimes(segs[n-2].Args) > 0 {
			// In a value path (`Type::<'a>::ASSOC`), type arguments may be
			// omitted for inference when only lifetime arguments are written;
			// still validate the lifetime argument count.
			kind, _, g := ck.userDecl(prefix)
			var lifetimes int
			if g != nil {
				_, _, lifetimes = genericCounts(g)
			} else if _, sg, ok := ck.stdDecl(prefix); ok {
				kind, lifetimes = sg.kind, sg.lifetimes
			} else {
				return
			}
			if lts := suppliedLifetimes(segs[n-2].Args); lts > lifetimes || (lts > 0 && lts < lifetimes) {
				ck.errorf(prefix.Pos, "E0107", "%s takes %s but %s supplied", kind, plural(lifetimes, "lifetime argument"), strings.Replace(suppliedWord(lts), "generic", "lifetime", 1))
			}
			return
		}
		ck.checkTypeArgCount(prefix)
		return
	}
	// A tuple struct constructor is itself the type: `L::<'static>(..)`.
	if a := segs[n-1].Args; a != nil && !a.Paren && suppliedLifetimes(a) > 0 {
		if d, ok := ent.(*TypeDef); ok && d.Kind == TDStruct {
			ck.checkTypeArgCount(path)
		}
	}
}

// turbofishCount reports E0107 at pos when the explicit generic or lifetime
// arguments of a call of fd do not match its declared parameters.
func (ck *checker) turbofishCount(args *syntax.GenericArgs, fd *FnDef, kind string, pos syntax.Pos) {
	if pos.Line == 0 || args == nil || args.Paren {
		return
	}
	params, _, totalLts := genericCounts(&fd.Item.Sig.Generics)
	if lts := suppliedLifetimes(args); lts > 0 {
		earlyLts := earlyBoundLifetimeCount(&fd.Item.Sig)
		if lts > totalLts || lts < earlyLts {
			want := earlyLts
			if lts > totalLts {
				want = totalLts
			}
			ck.errorf(pos, "E0107", "%s takes %s but %s supplied", kind, plural(want, "lifetime argument"), strings.Replace(suppliedWord(lts), "generic", "lifetime", 1))
			return
		}
	}
	got := suppliedArgs(args)
	if got == 0 {
		return
	}
	if got != params {
		ck.errorf(pos, "E0107", "%s takes %s but %s supplied", kind, plural(params, "generic argument"), suppliedWord(got))
	}
}

// earlyBoundLifetimeCount counts lifetime parameters of sig that are
// certainly early-bound: bounded (`'a: 'b`), mentioned in a `where` clause,
// or not appearing in any input parameter type (e.g. only in the return type).
func earlyBoundLifetimeCount(sig *syntax.FnSig) int {
	early := 0
	for _, p := range sig.Generics.Params {
		if p.Kind != syntax.LifetimeParam {
			continue
		}
		if len(p.Bounds) > 0 || mentionsLifetime(sig.Generics.Where, p.Name) {
			early++
			continue
		}
		inInput := false
		if sig.SelfParam != nil {
			if sig.SelfParam.Lifetime == p.Name || mentionsLifetime(sig.SelfParam.Type, p.Name) {
				inInput = true
			}
		}
		for _, param := range sig.Params {
			if mentionsLifetime(param.Type, p.Name) {
				inInput = true
				break
			}
		}
		if !inInput {
			early++
		}
	}
	return early
}

// methodTurbofish reports E0107 for `x.m::<..>()` when the method m of x's
// type is certainly one function of the user crate (see turboMethod).
func (ck *checker) methodTurbofish(e *syntax.MethodCallExpr, recv *Ty) {
	if e.Turbo == nil || e.Turbo.Paren {
		return
	}
	if fd := ck.turboMethod(recv, e.Method); fd != nil {
		ck.turbofishCount(e.Turbo, fd, "method", e.Pos)
	}
}

// turboMethod returns the user function a method call of name on a value
// of type recv certainly resolves to, or nil: the impls written for recv's
// type (after references) provide it, all with the same generic
// parameter count; std provides no method of that name for the type (no
// universal, blanket or derived one either); and no blanket or
// reference/pointer impl of the user crate provides it.
func (ck *checker) turboMethod(recv *Ty, name string) *FnDef {
	t := stripRefs(recv)
	if !t.known() || universalTable[name] != nil || universalExtra[name] != nil || derivedMethodTraits[name] != "" {
		return nil
	}
	d := t.Def
	intLit := d == litIntDef
	switch {
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main:
	case intLit:
		if realStdMethods["int"][name] {
			return nil
		}
	case d == tupleDef && len(t.Args) == 0:
		switch name {
		case "extend", "report", "hash", "default", "fmt", "type_id":
			return nil
		}
	default:
		key := stdMethodKey(d)
		if key == "" || realStdMethods[key][name] {
			return nil
		}
	}
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
		for _, im := range d.Impls {
			if im.Trait != nil {
				continue
			}
			if f := im.Fns[name]; f != nil && f.Item != nil {
				return f
			}
		}
	}
	var found *FnDef
	params := -1
	for _, im := range ck.in.g.userImpls {
		f := im.Fns[name]
		if f == nil && im.Trait != nil {
			f = im.Trait.Fns[name] // a default method of the trait
		}
		if f == nil {
			continue
		}
		if intLit {
			if im.SelfDef == nil || im.SelfDef == refDef || im.SelfDef == ptrDef || im.SelfDef == boxDef {
				return nil
			}
			if !isIntDef(im.SelfDef) {
				continue
			}
		} else if im.SelfDef != d {
			if im.SelfDef == nil || im.SelfDef == refDef || im.SelfDef == ptrDef || im.SelfDef == boxDef {
				return nil
			}
			continue
		}
		if f.Item == nil {
			return nil
		}
		n, _, _ := genericCounts(&f.Item.Sig.Generics)
		if params >= 0 && n != params {
			return nil
		}
		params, found = n, f
	}
	return found
}

func hasImplTrait(t syntax.Type) bool {
	switch t := t.(type) {
	case *syntax.ImplTraitType:
		return true
	case *syntax.RefType:
		return hasImplTrait(t.Elem)
	case *syntax.PtrType:
		return hasImplTrait(t.Elem)
	case *syntax.SliceType:
		return hasImplTrait(t.Elem)
	case *syntax.ArrayType:
		return hasImplTrait(t.Elem)
	case *syntax.ParenType:
		return hasImplTrait(t.Elem)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			if hasImplTrait(e) {
				return true
			}
		}
	case *syntax.PathType:
		for _, s := range t.Path.Segments {
			if s.Args != nil && !s.Args.Paren {
				for _, a := range s.Args.Args {
					if hasImplTrait(a.Type) {
						return true
					}
				}
			}
		}
	}
	return false
}

// lifetimeUse counts the lifetime positions of a written type: elided ones
// (`&T`, `'_`, a user type with lifetime parameters written without them)
// and named ones. opaque is set when the type contains something whose
// lifetimes the count cannot see (dyn/impl Trait, fn pointers, Self).
type lifetimeUse struct {
	elided, named int
	opaque        bool
}

func (ck *checker) lifetimes(t syntax.Type, u *lifetimeUse) {
	switch t := t.(type) {
	case nil:
	case *syntax.RefType:
		if t.Lifetime == "" || t.Lifetime == "'_" {
			u.elided++
		} else {
			u.named++
		}
		ck.lifetimes(t.Elem, u)
	case *syntax.PtrType:
		ck.lifetimes(t.Elem, u)
	case *syntax.SliceType:
		ck.lifetimes(t.Elem, u)
	case *syntax.ArrayType:
		ck.lifetimes(t.Elem, u)
	case *syntax.ParenType:
		ck.lifetimes(t.Elem, u)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			ck.lifetimes(e, u)
		}
	case *syntax.NeverType, *syntax.InferType:
	case *syntax.PathType:
		p := t.Path
		if p.QSelf != nil || len(p.Segments) == 0 {
			u.opaque = true
			return
		}
		if len(p.Segments) == 1 && p.Segments[0].Name == "Self" {
			u.opaque = true
			return
		}
		givenLts := 0
		for _, s := range p.Segments {
			if s.Args == nil {
				continue
			}
			if s.Args.Paren {
				u.opaque = true // Fn(&T) -> &U has its own elision scope
				return
			}
			for _, a := range s.Args.Args {
				switch {
				case a.Lifetime == "'_":
					u.elided++
					givenLts++
				case a.Lifetime != "":
					u.named++
					givenLts++
				case a.AssocName != "":
					u.opaque = true
					return
				default:
					ck.lifetimes(a.Type, u)
				}
			}
		}
		if givenLts == 0 {
			if _, _, g := ck.userDecl(p); g != nil {
				_, _, lts := genericCounts(g)
				u.elided += lts
			}
		}
	default:
		// dyn / impl Trait, fn pointers, macro types.
		u.opaque = true
	}
}

// checkFieldLifetimes reports E0106 for an elided lifetime in a struct,
// enum or union field, or a type alias, where elision is not allowed.
func (ck *checker) checkFieldLifetimes(t syntax.Type, pos syntax.Pos) {
	var u lifetimeUse
	ck.lifetimes(t, &u)
	if u.elided == 0 {
		return
	}
	if p := typePos(t); p.Line != 0 {
		pos = p
	}
	ck.errorf(pos, "E0106", "missing lifetime specifier")
}

// checkFnLifetimes reports E0106 for an elided lifetime in a function's
// return type that the elision rules cannot fill: no `&self`, and the
// parameters hold no lifetime or more than one.
func (ck *checker) checkFnLifetimes(sig *syntax.FnSig, pos syntax.Pos) {
	if sig.Ret == nil {
		return
	}
	var out lifetimeUse
	ck.lifetimes(sig.Ret, &out)
	if out.elided == 0 {
		return
	}
	if sp := sig.SelfParam; sp != nil {
		if sp.Ref || sp.Type != nil {
			return // `&self` (or a typed self) supplies the lifetime
		}
		return // by-value self: Self's own lifetimes are not visible here
	}
	var in lifetimeUse
	for _, p := range sig.Params {
		ck.lifetimes(p.Type, &in)
	}
	if in.opaque || in.elided+in.named == 1 {
		return
	}
	if p := typePos(sig.Ret); p.Line != 0 {
		pos = p
	}
	ck.errorf(pos, "E0106", "missing lifetime specifier")
}

// missingTraitItems reports E0046 for an impl of a user trait that lacks
// a required item: a method without a default body, an associated type
// without a default, or an associated const without a value.
func (ck *checker) missingTraitItems(it *syntax.ImplItem) {
	if it.Negative || it.Default {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil) })
	tr, ok := ent.(*TraitDef)
	if !ok || tr.Mod == nil || tr.Mod.Crate != ck.in.g.main || tr.Item == nil {
		return
	}
	have := map[string]bool{}
	for _, sub := range it.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch s := sub.(type) {
		case *syntax.FnItem:
			have["fn "+s.Name] = true
		case *syntax.ConstItem:
			have["const "+s.Name] = true
		case *syntax.TypeAliasItem:
			have["type "+s.Name] = true
		case *syntax.MacroItem:
			return // items produced by the expansion are not visible here
		}
	}
	var missing []string
	for _, sub := range tr.Item.Items {
		if !ck.in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch s := sub.(type) {
		case *syntax.FnItem:
			if s.Body == nil && !have["fn "+s.Name] {
				missing = append(missing, s.Name)
			}
		case *syntax.ConstItem:
			if s.Value == nil && !have["const "+s.Name] {
				missing = append(missing, s.Name)
			}
		case *syntax.TypeAliasItem:
			if s.Type == nil && !have["type "+s.Name] {
				missing = append(missing, s.Name)
			}
		case *syntax.MacroItem:
			return
		}
	}
	if len(missing) > 0 {
		ck.errorf(it.Pos, "E0046", "not all trait items implemented, missing: `%s`", strings.Join(missing, "`, `"))
	}
}

// constEval evaluates the initializer of a free, non-generic const or
// static, as rustc does at compile time, and reports a panic during the
// evaluation (overflow, out-of-bounds index, failed assert, ...) as E0080.
// Failures of gorust's own evaluator are not reported.
func (ck *checker) constEval(value syntax.Expr, ty syntax.Type, static bool, pos syntax.Pos) {
	ck.constEvalDef(nil, value, ty, static, pos)
}

func (ck *checker) constEvalDef(cd *ConstDef, value syntax.Expr, ty syntax.Type, static bool, pos syntax.Pos) {
	if value == nil || len(ck.generics) > 0 {
		return
	}
	if cd != nil && ck.reportedConstCycle[cd] {
		return
	}
	var want *Ty
	ck.quiet(func() { want = ck.in.resolveTyIn(ty, ck.mod, nil, nil) })
	var p *RustPanic
	if cd != nil && !static {
		cd.evaluating = true
		ck.in.constStack = append(ck.in.constStack, cd)
		defer func() {
			cd.evaluating = false
			ck.in.constStack = ck.in.constStack[:len(ck.in.constStack)-1]
		}()
	}
	p = ck.evalPanicFor(cd, value, want, static, pos)
	if p == nil {
		return
	}
	if p.Pos.Line != 0 {
		pos = panicSite(value, p.Pos)
	}
	what := "evaluation of constant value failed"
	if static {
		what = "could not evaluate static initializer"
	}
	ck.errorf(pos, "E0080", "%s: %s", what, p.Msg)
}

// evalPanic evaluates the constant expression value (of type want, when
// known) and returns the panic Rust itself would raise evaluating it, or nil
// (also when gorust's evaluator cannot evaluate it).
func (ck *checker) evalPanic(value syntax.Expr, want *Ty) *RustPanic {
	return ck.evalPanicFor(nil, value, want, false, syntax.Pos{})
}

func (ck *checker) evalPanicAt(value syntax.Expr, want *Ty, fallback syntax.Pos) *RustPanic {
	return ck.evalPanicFor(nil, value, want, false, fallback)
}

func (ck *checker) evalPanicFor(cd *ConstDef, value syntax.Expr, want *Ty, static bool, fallback syntax.Pos) *RustPanic {
	in := ck.in
	depth := in.depth
	tracked, trackLoc, mutPlace, callerMod, callerFr := in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr
	savedCheck, savedInStatic, savedInitStatic := in.constCheck, in.constInStatic, in.initStatic
	savedStaticCells, savedExternCells, savedFreedCells := in.staticCells, in.externCells, in.freedCells
	savedCallPos, savedConstCallPos := in.callPos, in.constCallPos
	in.constCheck = true
	in.constInStatic = static
	in.callPos = syntax.Pos{}
	in.constCallPos = syntax.Pos{}
	if static {
		in.initStatic = cd
	} else {
		in.initStatic = nil
	}
	if in.staticCells == nil {
		in.staticCells = map[*Value]*ConstDef{}
	}
	if in.externCells == nil {
		in.externCells = map[*Value]string{}
	}
	in.freedCells = map[*Value]bool{}
	in.constCycle = nil
	var p *RustPanic
	func() {
		defer func() {
			if r := recover(); r != nil {
				p, _ = r.(*RustPanic)
				if p != nil && in.depth > 0 && in.constCallPos.Line != 0 {
					p.Pos = in.constCallPos
				}
				if ce, ok := r.(*CompileError); ok && ce.Code == "E0391" {
					// A layout or constant-evaluation cycle.
					pos := ce.Pos
					if pos.Line == 0 {
						pos = fallback
					}
					ck.errorf(pos, ce.Code, "%s", ce.Msg)
					if len(in.constCycle) > 0 {
						if ck.reportedConstCycle == nil {
							ck.reportedConstCycle = map[any]bool{}
						}
						for _, k := range in.constCycle {
							ck.reportedConstCycle[k] = true
						}
					}
				}
				if x, ok := r.(*ExitError); ok && x.Code == 134 {
					// gorust's call depth limit: rustc's evaluator stops at
					// its frame limit, reported at the first call of value.
					p = &RustPanic{Msg: "reached the configured maximum number of stack frames", Explicit: true, Pos: firstCall(value)}
				}
				in.depth, in.ctl = depth, ctlNone
				in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr = tracked, trackLoc, mutPlace, callerMod, callerFr
			}
			in.constCheck, in.constInStatic, in.initStatic = savedCheck, savedInStatic, savedInitStatic
			in.staticCells, in.externCells, in.freedCells = savedStaticCells, savedExternCells, savedFreedCells
			in.callPos, in.constCallPos = savedCallPos, savedConstCallPos
		}()
		in.stepBudget = 2_000_000
		defer func() { in.stepBudget = 0 }()
		in.evalConstExpr(value, ck.mod, want)
	}()
	if p == nil || !genuinePanic(p) {
		return nil
	}
	return p
}

// firstCall returns the start of the first call expression in e, or the
// start of e.
func firstCall(e syntax.Expr) syntax.Pos {
	pos := leftmost(e).ExprPos()
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		switch c := n.(type) {
		case *syntax.CallExpr, *syntax.MethodCallExpr:
			pos, found = leftmost(c.(syntax.Expr)).ExprPos(), true
		}
		return !found
	})
	return pos
}

// panicSite is where rustc reports a panic raised at pos while evaluating
// e: an overflowing or dividing operator, or an out-of-bounds index, is
// reported at the start of its whole expression (outermost parentheses
// included), anything else at pos.
func panicSite(e syntax.Expr, pos syntax.Pos) syntax.Pos {
	var op syntax.Expr
	visitSyntax(e, func(n any) bool {
		switch x := n.(type) {
		case *syntax.BinaryExpr:
			if x.ExprPos() == pos {
				op = x
			}
		case *syntax.UnaryExpr:
			if x.ExprPos() == pos {
				op = x
			}
		case *syntax.IndexExpr:
			if x.ExprPos() == pos {
				op = x
			}
		case *syntax.MethodCallExpr:
			if x.ExprPos() == pos {
				op = x
			}
		case *syntax.FieldExpr:
			if x.ExprPos() == pos {
				op = x
			}
		}
		return op == nil
	})
	if op == nil {
		return pos
	}
	site := leftmost(op).ExprPos()
	found := false
	visitSyntax(e, func(n any) bool {
		if p, ok := n.(*syntax.ParenExpr); ok && !found && unparenExpr(p) == op {
			site, found = p.ExprPos(), true
		}
		return !found
	})
	return site
}

// genuinePanic reports whether p is a panic Rust itself would raise
// (arithmetic overflow, an out-of-bounds index, an explicit panic or
// failed assertion, unwrap/expect), as opposed to a limitation of
// gorust's evaluator.
func genuinePanic(p *RustPanic) bool {
	if p.Explicit || p.ConstUB || p.Payload.T != VUnit || p.Payload.R != nil {
		return true // panic!/assert!/expect with a payload, or genuine const UB
	}
	for _, prefix := range []string{
		"attempt to ", "index out of bounds", "explicit panic", "assertion",
		"called `Option::unwrap()`", "called `Result::unwrap()`", "not yet implemented",
		"not implemented", "internal error: entered unreachable code", "entered unreachable code",
		"from_ascii_radix: ", "from_ascii_bytes_radix: ",
	} {
		if strings.HasPrefix(p.Msg, prefix) {
			return true
		}
	}
	return false
}

// deriveTraitMods maps derivable std traits to the prelude module that
// defines them.
var deriveTraitMods = map[string]string{
	"Clone": "clone", "Copy": "marker", "PartialEq": "cmp", "Eq": "cmp",
	"PartialOrd": "cmp", "Ord": "cmp", "Hash": "hash", "Debug": "fmt", "Default": "default",
}

// checkDerives reports derives whose generated impl cannot compile: a
// field type that certainly lacks the derived trait (a user type with no
// impl, a float for Eq/Ord/Hash, an owning std type or &mut for Copy), or
// Copy derived without Clone. Generic parameters are bounded by the
// derive itself and are not judged.
func (ck *checker) checkDerives(name string, g *syntax.Generics, fieldLists [][]syntax.Field, enum bool, pos syntax.Pos) {
	def, ok := ck.mod.Types[name].(*TypeDef)
	if !ok || len(def.Derives) == 0 {
		return
	}
	ck.derivedDefs = append(ck.derivedDefs, def)
	ck.checkPackedDerives(def, g, fieldLists, enum)
	env := map[string]*Ty{}
	for _, p := range g.Params {
		if p.Kind != syntax.LifetimeParam {
			env[p.Name] = &Ty{K: TyParam, Name: p.Name}
		}
	}
	if def.Derives["Copy"] && !def.Derives["Clone"] && !ck.userImplements(def, "Clone") {
		ck.errorf(pos, "E0277", "the trait bound `%s: Clone` is not satisfied", name)
	}
	if def.Kind == TDUnion && def.Derives["Clone"] && !def.Derives["Copy"] && !ck.userImplements(def, "Copy") {
		at := pos
		if si, ok := def.Item.(*syntax.StructItem); ok {
			for _, a := range si.Attrs {
				if a.Path == "derive" {
					for _, t := range a.Tokens {
						if t.Kind == syntax.Ident && t.Text == "Clone" && t.Pos.Line > 0 {
							at = t.Pos
						}
					}
				}
			}
		}
		ck.errorf(at, "E0277", "the trait bound `%s: Copy` is not satisfied", name)
	}
	traits := make([]string, 0, len(def.Derives))
	for tr := range def.Derives {
		traits = append(traits, tr)
	}
	sort.Strings(traits)
	for _, tr := range traits {
		if deriveTraitMods[tr] == "" || tr == "Default" && enum {
			continue
		}
	fields:
		for _, fs := range fieldLists {
			for _, f := range fs {
				var t *Ty
				ck.quiet(func() { t = ck.in.resolveTyIn(f.Type, def.Mod, env, nil) })
				if !ck.fieldLacksIn(t, tr, 0, true) {
					continue
				}
				ft := diagTypeName(t)
				at := pos // rustc points at the field
				if f.Start.Line != 0 {
					at = f.Start
				}
				switch tr {
				case "Copy":
					ck.errorf(pos, "E0204", "the trait `Copy` cannot be implemented for this type")
				case "PartialEq":
					ck.errorf(at, "E0369", "binary operation `==` cannot be applied to type `%s`", ft)
				case "Debug":
					ck.errorf(at, "E0277", "`%s` doesn't implement `Debug`", ft)
				default:
					ck.errorf(at, "E0277", "the trait bound `%s: %s` is not satisfied", ft, tr)
				}
				break fields
			}
		}
	}
}

// userImplements reports whether user type def has an impl, derive or
// applicable blanket impl of the derivable std trait named tr.
func (ck *checker) userImplements(def *TypeDef, tr string) bool {
	return ck.implementsTrait(def, ck.stdTrait(deriveTraitMods[tr], tr))
}

// fieldLacks reports whether field type t certainly does not implement the
// derivable trait tr.
func (ck *checker) fieldLacks(t *Ty, tr string) bool {
	return ck.fieldLacksIn(t, tr, 0, false)
}

func (ck *checker) fieldLacksIn(t *Ty, tr string, depth int, inDerive bool) bool {
	if depth > 8 {
		return false
	}
	if t != nil && t.K == TyDyn && (tr == "PartialEq" || tr == "PartialOrd") && len(t.Traits) > 0 {
		allForeign := true
		for _, td := range t.Traits {
			if td.Mod != nil && td.Mod.Crate == ck.in.g.main {
				allForeign = false
				break
			}
		}
		if allForeign {
			return true
		}
	}
	if !t.known() {
		return false
	}
	d := t.Def
	switch {
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion):
		if !ck.userImplements(d, tr) {
			return true
		}
		// `#[derive(Tr)]` on a generic ADT bounds every type parameter by Tr
		// unless a manual or blanket impl supplies Tr independently.
		if d.Derives[tr] && len(t.Args) > 0 {
			td := ck.stdTrait(deriveTraitMods[tr], tr)
			if td != nil && !ck.in.typeImplementsDirect(d, td) && !ck.hasBlanketFor(td) {
				if g := adtGenerics(d); g != nil {
					k := 0
					for _, p := range g.Params {
						if p.Kind == syntax.LifetimeParam {
							continue
						}
						if p.Kind == syntax.TypeParam && k < len(t.Args) {
							a := t.Args[k]
							if a != nil && (ck.fieldLacksIn(a, tr, depth+1, inDerive) || !inDerive && a.K == TyParam && ck.lacksTrait(a, td)) {
								return true
							}
						}
						k++
					}
				}
			}
		}
		return false
	case d == f32Def || d == f64Def || d == litFloatDef:
		return tr == "Eq" || tr == "Ord" || tr == "Hash"
	case (tr == "Ord" || tr == "PartialOrd") && isRangeDef(d):
		return true
	case tr == "Copy" && (d == stringDef || d == vecDef || d == boxDef || d == strDef || d == sliceDef || d == refDef && t.Mut || d == rangeDefs["Range"] || d == rangeDefs["RangeFrom"] || d == rangeDefs["RangeInclusive"] || d.Kind == TDNative && (d.Name == "Rc" || d.Name == "Arc")):
		return true
	case tr == "Clone" && (d == strDef || d == sliceDef || d == refDef && t.Mut):
		return true
	case tr == "Default" && d == arrayDef && t.Len > 32:
		return true
	case tr == "Default" && d == refDef:
		if inner := t.arg(0); inner.known() {
			id := inner.Def
			if scalarTy(inner) || id == tupleDef || id == optionDef || id == resultDef || id == vecDef || id == stringDef || id == arrayDef || id == boxDef || (id.Kind == TDNative && id.Name == "Path") {
				return true
			}
		}
		return false
	}
	// std containers implement a derivable trait exactly when their
	// contents do (Option, Result, tuples and arrays for all of them; Vec
	// and Box for all but Copy and Default). Default is not judged for
	// Result and arrays, whose rules differ, and Option is Default for any
	// content.
	structural := false
	switch {
	case d == tupleDef:
		structural = true
	case d == optionDef || d == resultDef || d == arrayDef || d.Kind == TDNative && d.Name == "ManuallyDrop":
		structural = tr != "Default"
	case d == vecDef || d == boxDef:
		structural = tr != "Default" && tr != "Copy"
	case d.Kind == TDNative && (d.Name == "Rc" || d.Name == "Arc"):
		structural = tr == "PartialEq" || tr == "Eq" || tr == "PartialOrd" || tr == "Ord" || tr == "Hash"
	}
	if structural {
		for _, a := range t.Args {
			// `Box<str>` has every derivable trait but Copy and Default, and
			// `Box<[T]>` those of T.
			if d == boxDef && a.known() {
				if a.Def == strDef {
					continue
				}
				if a.Def == sliceDef {
					a = a.arg(0)
				}
			}
			if ck.fieldLacksIn(a, tr, depth+1, inDerive) {
				return true
			}
		}
	}
	return false
}

// stdTrait returns the std trait mod::name, or nil.
func (ck *checker) stdTrait(mod, name string) *TraitDef {
	var td *TraitDef
	ck.quiet(func() { td, _ = ck.in.stdModule(mod).Types[name].(*TraitDef) })
	return td
}

// implementsTrait reports whether user type def has an impl, derive or
// applicable blanket impl of td.
func (ck *checker) implementsTrait(def *TypeDef, td *TraitDef) bool {
	if td == nil || def.Derives[td.Name] || ck.in.typeImplementsDirect(def, td) {
		return true
	}
	for _, i := range ck.in.g.blanketImpls {
		if i.Trait == td && i.SelfDef == nil && ck.in.blanketApplies(i, defTy(def)) {
			return true
		}
	}
	return false
}

// notIterable reports whether a `for` loop over a value of type t cannot
// compile: t is a primitive scalar, a string (`str`, `String` or a reference
// to one: no crate may give them IntoIterator), an unsized slice by value, a
// reference to a reference to a std vector, array, slice or string (std
// iterates neither), or a user struct, enum or union with no Iterator or
// IntoIterator impl.
func (ck *checker) notIterable(t *Ty) bool {
	if !t.known() {
		return false
	}
	d := t.Def
	if isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef || d == strDef || d == stringDef || d == sliceDef || d == fnItemDef || d == closureDef || d == futureDef {
		return true // a `[T]` by value (`v[1..]`) is unsized: not IntoIterator
	}
	if d == refDef {
		in := t.arg(0)
		if in != nil && in.K == TyDyn && !t.Mut && len(in.Traits) > 0 && in.Traits[0].Mod != nil && in.Traits[0].Mod.Crate == ck.in.g.std && (in.Traits[0].Name == "IntoIterator" || in.Traits[0].Name == "Iterator") {
			return true
		}
		if !in.known() {
			return false
		}
		if in.Def == strDef || in.Def == stringDef || scalarTy(in) || in.Def == fnItemDef || in.Def == closureDef || in.Def == futureDef || (!t.Mut && in.Def == iterDef) {
			return true
		}
		if in.Def == refDef {
			x := in
			for x.known() && x.Def == refDef {
				x = x.arg(0)
			}
			switch {
			case !x.known():
			case x.Def == vecDef, x.Def == arrayDef, x.Def == sliceDef, x.Def == strDef, x.Def == stringDef, x.Def == iterDef:
				return true
			}
		}
		return false
	}
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main || d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion {
		return false
	}
	return !ck.implementsTrait(d, ck.stdTrait("iter", "Iterator")) && !ck.implementsTrait(d, ck.stdTrait("iter", "IntoIterator"))
}

// missingAssoc reports, for `Type::name` with Type a user struct, enum or
// union, the kind of item rustc looked for when no variant, inherent or
// trait item, derived or universal method of that name exists ("" when
// one may exist).
func (ck *checker) missingAssoc(t *Ty, name string) string {
	if !t.known() {
		return ""
	}
	d := t.Def
	if isIntDef(d) || isFloatDef(d) || d == boolDef || d == charDef {
		if d != litIntDef && d != litFloatDef && !primAssocConsts[name] && ck.stdMissingMethod(d, name) {
			return "associated function or constant"
		}
		return ""
	}
	switch d {
	case vecDef, stringDef, optionDef, resultDef:
		// `Vec::<Q>::mew()`: judged against the names rustdoc lists.
		if _, ok := d.VariantIdx[name]; ok || !ck.stdMissingMethod(d, name) {
			return ""
		}
		if d.Kind == TDEnum {
			return "variant, associated function, or constant"
		}
		return "associated function or constant"
	}
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main || d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion {
		return ""
	}
	if _, ok := d.VariantIdx[name]; ok {
		return ""
	}
	if universalTable[name] != nil || universalExtra[name] != nil {
		return ""
	}
	if m := ck.in.derivedMethod(d, name); m != nil {
		return ""
	}
	found := true
	ck.quiet(func() {
		fn, _, cv, native := ck.in.findAssoc(t, name, nil)
		found = fn != nil || cv != nil || native != nil
	})
	if found || ck.anyTraitItemImplemented(d, name) {
		return ""
	}
	if d.Kind == TDEnum {
		return "variant, associated function, or constant"
	}
	return "associated function or constant"
}

// primAssocConsts are the associated constants of the primitive types.
var primAssocConsts = map[string]bool{
	"MIN": true, "MAX": true, "BITS": true, "EPSILON": true, "NAN": true, "INFINITY": true,
	"NEG_INFINITY": true, "MIN_POSITIVE": true, "RADIX": true, "DIGITS": true,
	"MANTISSA_DIGITS": true, "MIN_EXP": true, "MAX_EXP": true, "MIN_10_EXP": true,
	"MAX_10_EXP": true, "REPLACEMENT_CHARACTER": true, "UNICODE_VERSION": true,
}

// assocTypeWord names the type of `Type::name` in an E0599 message as
// rustc does ("type `u32`", "struct `Foo`").
func assocTypeWord(t *Ty) string {
	d := t.Def
	if d.Mod == nil || d.Kind == TDPrim {
		return "type `" + diagTypeName(t) + "`"
	}
	return kindWord(d) + " `" + d.Name + "`"
}

// patAssocMissing reports E0599 for a pattern path `Type::name` (a path,
// tuple-struct or struct pattern) whose type has no variant, associated
// constant or function of that name; struct patterns on an enum report
// a missing variant. It returns whether it reported.
func (ck *checker) patAssocMissing(path *syntax.Path, structPat bool) bool {
	if path == nil || path.QSelf != nil || len(path.Segments) < 2 {
		return false
	}
	segs := path.Segments
	last := segs[len(segs)-1]
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Pos: path.Pos, Global: path.Global, Segments: segs[:len(segs)-1]}, nsType, ck.mod, nil)
	})
	var t *Ty
	switch d := ent.(type) {
	case *TypeDef:
		t = defTy(d)
	default:
		return false
	}
	if structPat && t.Def.Kind == TDEnum && t.Def.Mod != nil && t.Def.Mod.Crate == ck.in.g.main {
		if _, ok := t.Def.VariantIdx[last.Name]; !ok {
			ck.errorf(last.Pos, "E0599", "no variant named `%s` found for enum `%s`", last.Name, t.Def.Name)
			return true
		}
		return false
	}
	if kind := ck.missingAssoc(t, last.Name); kind != "" {
		ck.errorf(last.Pos, "E0599", "no %s named `%s` found for %s in the current scope", kind, last.Name, assocTypeWord(t))
		return true
	}
	return false
}

// paramAssocMissing reports E0599 for a value path `T::name` on a type
// parameter none of whose bounds provides a function or constant name
// (`T::Item` naming an associated type).
func (ck *checker) paramAssocMissing(path *syntax.Path) bool {
	if path == nil || path.QSelf != nil || path.Global || len(path.Segments) != 2 {
		return false
	}
	p, last := path.Segments[0], path.Segments[1]
	if p.Args != nil || !ck.isGeneric(p.Name) || ck.hasVar(p.Name) || !ck.paramLacksMethod(p.Name, last.Name) {
		return false
	}
	ck.errorf(last.Pos, "E0599", "no associated function or constant named `%s` found for type parameter `%s` in the current scope", last.Name, p.Name)
	return true
}

// anyTraitItemImplemented reports whether some trait that def implements
// (directly, by derive, or through a blanket impl), or one of its
// supertraits, has an item called name.
func (ck *checker) anyTraitItemImplemented(def *TypeDef, name string) bool {
	has := func(tr *TraitDef) bool {
		for _, t := range append([]*TraitDef{tr}, ck.in.supertraits(tr)...) {
			if _, ok := t.Fns[name]; ok {
				return true
			}
			if _, ok := t.Consts[name]; ok {
				return true
			}
		}
		return false
	}
	for _, im := range def.Impls {
		if im.Trait != nil && has(im.Trait) {
			return true
		}
	}
	for _, im := range ck.in.g.blanketImpls {
		if im.Trait != nil && has(im.Trait) {
			return true
		}
	}
	for tr := range def.Derives {
		if mod := deriveTraitMods[tr]; mod != "" {
			if td := ck.stdTrait(mod, tr); td != nil && has(td) {
				return true
			}
		}
	}
	return false
}
