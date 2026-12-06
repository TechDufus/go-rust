package interp

import (
	"github.com/TechDufus/go-rust/syntax"
)

// Cycle checks (E0391):
// - Supertrait cycles (`trait A: A {}`, `trait A: B {} trait B: A {}`, via `where Self: B`)
// - Implied-bounds cycles via associated-type bounds (`trait B: A<T: B> {}`)
// - Trait default type-parameter cycles (`trait Foo<X = Box<dyn Foo>> {}`)
// - Supertrait and generic-bound associated-type self-reference cycles
//   (`trait T: Iterator<Item = Self::Item> {}`, `trait Baz: Foo + Bar<Self::Item> {}`,
//   `fn f<T: Tr<A = T::B>>() {}`)
// - Enum discriminant struct-literal cycles (`enum Alpha { V3 = Self::V1 {} as u8 }`)
// - Associated-constant evaluation cycles (`impl S { const A: u32 = Self::A; }`)

type traitParamKey struct {
	td  *TraitDef
	idx int
}

// traitCycles checks supertrait, implied-bounds, default-type-parameter,
// and supertrait associated-type cycles on a user trait definition.
func (ck *checker) traitCycles(td *TraitDef) {
	if td == nil || td.Item == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
		return
	}
	ck.checkSupertraitCycle(td)
	ck.checkImpliedBoundsCycle(td)
	ck.checkTraitDefaultCycles(td)
	ck.checkSuperAssocCycles(td)
}

// directSuperBounds yields every supertrait bound on td (both `trait T: ...`
// and `where Self: ...`).
func directSuperBounds(it *syntax.TraitItem) []syntax.Bound {
	out := make([]syntax.Bound, 0, len(it.Supertraits))
	for _, b := range it.Supertraits {
		if b.Trait != nil && !b.Maybe {
			out = append(out, b)
		}
	}
	for _, w := range it.Generics.Where {
		if !isBareSelfType(w.Type) {
			continue
		}
		for _, b := range w.Bounds {
			if b.Trait != nil && !b.Maybe {
				out = append(out, b)
			}
		}
	}
	return out
}

func (ck *checker) checkSupertraitCycle(start *TraitDef) {
	if ck.reportedSuperCycle[start] {
		return
	}
	bounds := directSuperBounds(start.Item)
	for _, b := range bounds {
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, start.Mod, nil).(*TraitDef) })
		if st == nil {
			continue
		}
		path := []*TraitDef{start}
		visited := map[*TraitDef]bool{}
		if cyc := ck.findSuperPath(st, start, path, visited); cyc != nil {
			pos := b.Trait.Pos
			if pos.Line == 0 {
				pos = start.Item.Pos
			}
			ck.errorf(pos, "E0391", "cycle detected when computing the super clauses of `%s`", start.Name)
			if ck.reportedSuperCycle == nil {
				ck.reportedSuperCycle = map[*TraitDef]bool{}
			}
			for _, t := range cyc {
				ck.reportedSuperCycle[t] = true
			}
			return
		}
	}
}

func (ck *checker) findSuperPath(cur, target *TraitDef, path []*TraitDef, visited map[*TraitDef]bool) []*TraitDef {
	if cur == target {
		return path
	}
	if visited[cur] || cur.Item == nil || cur.Mod == nil || cur.Mod.Crate != ck.in.g.main {
		return nil
	}
	visited[cur] = true
	path = append(path, cur)
	for _, b := range directSuperBounds(cur.Item) {
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, cur.Mod, nil).(*TraitDef) })
		if st == nil {
			continue
		}
		if cyc := ck.findSuperPath(st, target, path, visited); cyc != nil {
			return cyc
		}
	}
	return nil
}

// checkImpliedBoundsCycle detects cycles through associated-type bounds on
// supertraits, such as `trait B: A<T: B> {}` or `trait B: A<T: C> {} trait C: B {}`.
func (ck *checker) checkImpliedBoundsCycle(start *TraitDef) {
	if ck.reportedSuperCycle[start] || ck.reportedImpliedCycle[start] {
		return
	}
	for _, b := range directSuperBounds(start.Item) {
		for _, seg := range b.Trait.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				for _, ab := range a.AssocBound {
					if ab.Trait == nil || ab.Maybe {
						continue
					}
					var st *TraitDef
					ck.quiet(func() { st, _ = ck.in.resolvePathIn(ab.Trait, nsType, start.Mod, nil).(*TraitDef) })
					if st == nil {
						continue
					}
					visited := map[*TraitDef]bool{}
					if cyc := ck.findImpliedPath(st, start, []*TraitDef{start}, visited); cyc != nil {
						pos := ab.Trait.Pos
						if pos.Line == 0 {
							pos = start.Item.Pos
						}
						ck.errorf(pos, "E0391", "cycle detected when computing the implied clauses of `%s`", start.Name)
						if ck.reportedImpliedCycle == nil {
							ck.reportedImpliedCycle = map[*TraitDef]bool{}
						}
						for _, t := range cyc {
							ck.reportedImpliedCycle[t] = true
						}
						return
					}
				}
			}
		}
	}
}

func (ck *checker) findImpliedPath(cur, target *TraitDef, path []*TraitDef, visited map[*TraitDef]bool) []*TraitDef {
	if cur == target {
		return path
	}
	if visited[cur] || cur.Item == nil || cur.Mod == nil || cur.Mod.Crate != ck.in.g.main {
		return nil
	}
	visited[cur] = true
	path = append(path, cur)
	for _, b := range directSuperBounds(cur.Item) {
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, cur.Mod, nil).(*TraitDef) })
		if st != nil {
			if cyc := ck.findImpliedPath(st, target, path, visited); cyc != nil {
				return cyc
			}
		}
		for _, seg := range b.Trait.Segments {
			if seg.Args == nil {
				continue
			}
			for _, a := range seg.Args.Args {
				for _, ab := range a.AssocBound {
					if ab.Trait == nil || ab.Maybe {
						continue
					}
					var at *TraitDef
					ck.quiet(func() { at, _ = ck.in.resolvePathIn(ab.Trait, nsType, cur.Mod, nil).(*TraitDef) })
					if at != nil {
						if cyc := ck.findImpliedPath(at, target, path, visited); cyc != nil {
							return cyc
						}
					}
				}
			}
		}
	}
	return nil
}

// checkTraitDefaultCycles detects cycles in defaulted generic type parameters
// of traits, e.g. `trait Foo<X = Box<dyn Foo>> {}`.
func (ck *checker) checkTraitDefaultCycles(td *TraitDef) {
	idx := 0
	for _, p := range td.Item.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		curIdx := idx
		idx++
		if p.Kind != syntax.TypeParam || p.Default == nil {
			continue
		}
		startKey := traitParamKey{td, curIdx}
		if ck.reportedDefaultCycle[startKey] {
			continue
		}
		for _, edge := range ck.traitDefaultEdges(td, p.Default) {
			visited := map[traitParamKey]bool{}
			if cyc := ck.findDefaultCycle(edge.key, startKey, []traitParamKey{startKey}, visited); cyc != nil {
				pos := edge.pos
				if pos.Line == 0 {
					pos = p.Pos
				}
				ck.errorf(pos, "E0391", "cycle detected when computing type of `%s::%s`", td.Name, p.Name)
				if ck.reportedDefaultCycle == nil {
					ck.reportedDefaultCycle = map[traitParamKey]bool{}
				}
				for _, k := range cyc {
					ck.reportedDefaultCycle[k] = true
				}
				break
			}
		}
	}
}

type defaultEdge struct {
	key traitParamKey
	pos syntax.Pos
}

func (ck *checker) traitDefaultEdges(owner *TraitDef, defTy syntax.Type) []defaultEdge {
	var edges []defaultEdge
	checkPath := func(p *syntax.Path) {
		if p == nil || p.QSelf != nil || len(p.Segments) == 0 {
			return
		}
		var target *TraitDef
		ck.quiet(func() { target, _ = ck.in.resolvePathIn(p, nsType, owner.Mod, nil).(*TraitDef) })
		if target == nil || target.Item == nil || target.Mod == nil || target.Mod.Crate != ck.in.g.main {
			return
		}
		last := p.Segments[len(p.Segments)-1]
		supplied := 0
		if last.Args != nil {
			for _, a := range last.Args.Args {
				if a.Lifetime == "" && a.AssocName == "" && a.Type != nil {
					supplied++
				}
			}
		}
		pidx := 0
		for _, tp := range target.Item.Generics.Params {
			if tp.Kind == syntax.LifetimeParam {
				continue
			}
			if tp.Kind == syntax.TypeParam && pidx >= supplied && tp.Default != nil {
				edges = append(edges, defaultEdge{key: traitParamKey{target, pidx}, pos: p.Pos})
			}
			pidx++
		}
	}
	visitSyntax(defTy, func(n any) bool {
		switch n := n.(type) {
		case *syntax.PathType:
			checkPath(n.Path)
		case *syntax.DynTraitType:
			for _, b := range n.Bounds {
				checkPath(b.Trait)
			}
		case *syntax.ImplTraitType:
			for _, b := range n.Bounds {
				checkPath(b.Trait)
			}
		}
		return true
	})
	return edges
}

func (ck *checker) findDefaultCycle(cur, target traitParamKey, path []traitParamKey, visited map[traitParamKey]bool) []traitParamKey {
	if cur == target {
		return path
	}
	if visited[cur] || cur.td.Item == nil {
		return nil
	}
	visited[cur] = true
	path = append(path, cur)
	var defTy syntax.Type
	idx := 0
	for _, p := range cur.td.Item.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if idx == cur.idx && p.Kind == syntax.TypeParam {
			defTy = p.Default
			break
		}
		idx++
	}
	if defTy == nil {
		return nil
	}
	for _, edge := range ck.traitDefaultEdges(cur.td, defTy) {
		if cyc := ck.findDefaultCycle(edge.key, target, path, visited); cyc != nil {
			return cyc
		}
	}
	return nil
}

// checkSuperAssocCycles detects supertrait bounds that mention an unqualified
// `Self::Assoc` where that supertrait itself defines `Assoc`, e.g.:
//   - `trait T: Iterator<Item = Self::Item> {}`
//   - `trait Processor: Subscriber<Input = Self::Input> { type Input; }`
//   - `trait Baz: Foo + Bar<Self::Item> {}` (where `Bar` also defines `type Item`)
func (ck *checker) checkSuperAssocCycles(td *TraitDef) {
	if ck.reportedSuperCycle[td] {
		return
	}
	for _, b := range directSuperBounds(td.Item) {
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		if st == nil {
			continue
		}
		if assoc, _ := ck.boundMentionsOwnAssoc(b.Trait, "Self", st); assoc != "" {
			ck.errorf(td.Item.Pos, "E0391", "cycle detected when computing the super traits of `%s` with associated type name `%s`", td.Name, assoc)
			return
		}
	}
}

// genericBoundAssocCycles detects generic parameter bounds and where-clauses
// such as `fn f<T: Trait<A = T::B>>()` where `T::B` is an unqualified
// associated type defined by `Trait` (or one of its supertraits).
func (ck *checker) genericBoundAssocCycles(g *syntax.Generics) {
	typeParams := map[string]bool{}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			typeParams[p.Name] = true
		}
	}
	checkBounds := func(param string, bs []syntax.Bound) {
		for _, b := range bs {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if tr == nil {
				continue
			}
			if _, pos := ck.boundMentionsOwnAssoc(b.Trait, param, tr); pos.Line > 0 {
				ck.errorf(pos, "E0391", "cycle detected when computing the bounds for type parameter `%s`", param)
			}
		}
	}
	for _, p := range g.Params {
		if p.Kind == syntax.TypeParam {
			checkBounds(p.Name, p.Bounds)
		}
	}
	for _, w := range g.Where {
		pt, ok := w.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 1 {
			continue
		}
		name := pt.Path.Segments[0].Name
		if typeParams[name] {
			checkBounds(name, w.Bounds)
		}
	}
}

// boundMentionsOwnAssoc searches the arguments of trait bound p for an
// unqualified `subject::Assoc` path where tr (or one of its supertraits)
// defines an associated type named `Assoc`.
func (ck *checker) boundMentionsOwnAssoc(p *syntax.Path, subject string, tr *TraitDef) (string, syntax.Pos) {
	var foundName string
	var foundPos syntax.Pos
	scan := func(t syntax.Type) {
		visitSyntax(t, func(n any) bool {
			if foundName != "" {
				return false
			}
			pt, ok := n.(*syntax.PathType)
			if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global || len(pt.Path.Segments) != 2 {
				return true
			}
			if pt.Path.Segments[0].Name == subject {
				assoc := pt.Path.Segments[1].Name
				if ck.traitDefinesAssocType(tr, assoc, map[*TraitDef]bool{}) {
					foundName = assoc
					foundPos = pt.Path.Pos
					return false
				}
			}
			return true
		})
	}
	for _, seg := range p.Segments {
		if seg.Args == nil {
			continue
		}
		for _, a := range seg.Args.Args {
			if a.Type != nil {
				scan(a.Type)
			}
		}
		for _, inp := range seg.Args.Inputs {
			scan(inp)
		}
		if seg.Args.Output != nil {
			scan(seg.Args.Output)
		}
	}
	return foundName, foundPos
}

var stdTraitAssocTypes = map[string]map[string]bool{
	"Iterator":            {"Item": true},
	"DoubleEndedIterator": {"Item": true},
	"ExactSizeIterator":   {"Item": true},
	"FusedIterator":       {"Item": true},
	"IntoIterator":        {"Item": true, "IntoIter": true},
	"Deref":               {"Target": true},
	"DerefMut":            {"Target": true},
	"FnOnce":              {"Output": true},
	"FnMut":               {"Output": true},
	"Fn":                  {"Output": true},
	"Future":              {"Output": true},
	"IntoFuture":          {"Output": true, "IntoFuture": true},
	"Index":               {"Output": true},
	"IndexMut":            {"Output": true},
	"FromStr":             {"Err": true},
	"TryFrom":             {"Error": true},
	"TryInto":             {"Error": true},
	"Add":                 {"Output": true},
	"Sub":                 {"Output": true},
	"Mul":                 {"Output": true},
	"Div":                 {"Output": true},
	"Rem":                 {"Output": true},
	"Neg":                 {"Output": true},
	"Not":                 {"Output": true},
	"BitAnd":              {"Output": true},
	"BitOr":               {"Output": true},
	"BitXor":              {"Output": true},
	"Shl":                 {"Output": true},
	"Shr":                 {"Output": true},
}

func (ck *checker) traitDefinesAssocType(td *TraitDef, name string, seen map[*TraitDef]bool) bool {
	if td == nil || seen[td] {
		return false
	}
	seen[td] = true
	if td.Mod != nil && td.Mod.Crate == ck.in.g.std {
		if m := stdTraitAssocTypes[td.Name]; m != nil && m[name] {
			return true
		}
	}
	if td.Item == nil {
		return false
	}
	for _, sub := range td.Item.Items {
		if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == name {
			return true
		}
	}
	for _, b := range directSuperBounds(td.Item) {
		var st *TraitDef
		ck.quiet(func() { st, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		if ck.traitDefinesAssocType(st, name, seen) {
			return true
		}
	}
	return false
}

// enumDiscStructCycle detects struct-literal construction of the enum's own
// variant inside its discriminant (`V3 = Self::V1 {} as u8`), which triggers
// E0391 in rustc.
func (ck *checker) enumDiscStructCycle(it *syntax.EnumItem) {
	variants := map[string]bool{}
	for _, v := range it.Variants {
		variants[v.Name] = true
	}
	for _, v := range it.Variants {
		if v.Discriminant == nil {
			continue
		}
		reported := false
		visitSyntax(v.Discriminant, func(n any) bool {
			if reported {
				return false
			}
			se, ok := n.(*syntax.StructExpr)
			if !ok || se.Path == nil || se.Path.QSelf != nil || se.Path.Global || len(se.Path.Segments) != 2 {
				return true
			}
			first, second := se.Path.Segments[0].Name, se.Path.Segments[1].Name
			if (first == "Self" || first == it.Name) && variants[second] {
				ck.errorf(leftmost(v.Discriminant).ExprPos(), "E0391", "cycle detected when simplifying constant for `%s::%s`", it.Name, v.Name)
				reported = true
				return false
			}
			return true
		})
	}
}

// assocConstCycle checks concrete non-generic impl associated constants for
// E0391 evaluation cycles without introducing false E0080 errors.
func (ck *checker) assocConstCycle(it *syntax.ConstItem) {
	if ck.curImpl == nil || it.Value == nil || len(ck.curImpl.Generics.Params) > 0 || len(it.Generics.Params) > 0 {
		return
	}
	if exprHasCratePath(it.Value) {
		// In standalone submodule files checked without lib.rs, `crate::Foo`
		// can falsely resolve to the submodule's own `Foo`.
		return
	}
	im := ck.findLoadedImpl(ck.curImpl)
	if im == nil {
		return
	}
	key := assocConstKey{im, it.Name}
	if ck.reportedConstCycle[key] {
		return
	}
	in := ck.in
	depth := in.depth
	tracked, trackLoc, mutPlace, callerMod, callerFr := in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr
	in.constCycle = nil
	func() {
		defer func() {
			if r := recover(); r != nil {
				if ce, ok := r.(*CompileError); ok && ce.Code == "E0391" {
					pos := ce.Pos
					if pos.Line == 0 {
						pos = it.Pos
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
				in.depth, in.ctl = depth, ctlNone
				in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr = tracked, trackLoc, mutPlace, callerMod, callerFr
			}
		}()
		in.stepBudget = 2_000_000
		defer func() { in.stepBudget = 0 }()
		in.assocConst(im, it, ck.selfTy)
	}()
}

func (ck *checker) findLoadedImpl(item *syntax.ImplItem) *Impl {
	if ck.scopeTrait != nil {
		for _, im := range ck.scopeTrait.Impls {
			if im.Item == item {
				return im
			}
		}
	}
	if ck.selfTy.known() {
		for _, im := range ck.selfTy.Def.Impls {
			if im.Item == item {
				return im
			}
		}
	}
	return nil
}

func exprHasCratePath(e syntax.Expr) bool {
	found := false
	visitSyntax(e, func(n any) bool {
		if found {
			return false
		}
		if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 && pe.Path.Segments[0].Name == "crate" {
			found = true
			return false
		}
		return true
	})
	return found
}
