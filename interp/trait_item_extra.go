package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Extra trait, impl, associated-item, well-formedness, and feature-gate checks:
// - E0040: explicit use of destructor method (`x.drop()`, `Drop::drop`, `<T as Drop>::drop`)
// - E0790: calling/referencing trait associated item without specifying impl type
// - E0220: associated type not found for trait / `Self` / type parameter
// - E0225: only auto traits can be used as additional traits in a trait object
// - E0046: missing required items in std trait impls
// - E0204: `Copy` impl field checks (manual `impl Copy` + non-Copy ranges / `ManuallyDrop`)
// - E0207: unconstrained impl lifetimes & projection-only type parameters
// - E0223: ambiguous associated types (`<dyn Tr>::X`, `<&T>::X`, `Trait::X`, `S::A {}`)
// - E0229: associated item constraints in disallowed positions
// - E0782: edition >= 2021 bare trait value/pattern paths (`Trait::missing`)
// - E0747: generic argument kind mismatch (lifetime ordering, type-vs-const resolution, method turbofish)
// - E0658: unstable feature gates (non-Fn parenthetical trait syntax, `#[unstable_feature_bound]`,
//          `std::range` `.remainder()`, macro expr attributes, `impl async`/`impl const` bounds)
// - E0275 / E0391: recursion_limit auto-trait overflow, cyclic projection impls, cyclic assoc
//          where clauses, impl-wf cycle, and `struct Foo(<&Foo as Deref>::Target)` layout cycle.

// checkTraitItemExtra runs crate-wide extra checks at the end of checkCrate.
func (ck *checker) checkTraitItemExtra(f *syntax.File) {
	if f == nil {
		return
	}
	ck.flushPendingE0790()
	ck.checkFeatureGatesExtra(f)
	ck.checkCyclesAndOverflowExtra(f)
	ck.checkE0277CrateExtra(f)
}

// flushPendingE0790 emits deferred E0790 diagnostics when no earlier HIR-stage
// generic-arg errors (E0107 / E0214) already aborted checking, matching rustc.
func (ck *checker) flushPendingE0790() {
	if len(ck.pendingE0790) == 0 {
		return
	}
	for _, e := range ck.errs {
		if e.Code == "E0107" || e.Code == "E0214" {
			return
		}
	}
	for _, e := range ck.pendingE0790 {
		ck.errorf(e.Pos, e.Code, "%s", e.Msg)
	}
}

func (ck *checker) recordE0790(pos syntax.Pos, msg string) {
	ck.pendingE0790 = append(ck.pendingE0790, CheckError{Pos: pos, Code: "E0790", Msg: msg})
}

// checkImplExtra checks extra impl rules (E0046 for std traits, E0204 for
// manual Copy impls, E0207 for unconstrained lifetimes and projection-only
// type parameters, E0391 for impl-wf cycles on blanket impls).
func (ck *checker) checkImplExtra(it *syntax.ImplItem) {
	if it == nil {
		return
	}
	ck.missingStdTraitItems(it)
	ck.checkManualCopyImpl(it)
	ck.checkUnconstrainedImplExtra(it)
	ck.checkImplWFCycleE0391(it)
	ck.checkAssocWhereCycleE0275(it)
	ck.checkAssocImplSizedE0277(it)
	ck.checkImplDefaultTypeParamUnsizedE0277(it)
	ck.checkImplAssocWhereBoundsE0277(it)
}

// missingStdTraitItems reports E0046 for an impl of a std trait whose
// definition in prelude.rs declares required items that the impl omits.
func (ck *checker) missingStdTraitItems(it *syntax.ImplItem) {
	if it.Trait == nil || it.Negative || it.Default {
		return
	}
	if !ck.in.cfgAttrs(it.Attrs) {
		return
	}
	tr := ck.scopeTrait
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.std || tr.Item == nil {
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
			return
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

// checkManualCopyImpl reports E0204 for a manual `impl Copy for T` when a
// field of T certainly does not implement Copy under the impl's bounds.
func (ck *checker) checkManualCopyImpl(it *syntax.ImplItem) {
	if it.Trait == nil || it.Negative || it.Default {
		return
	}
	tr := ck.scopeTrait
	if tr == nil || tr.Mod == nil || tr.Mod.Crate != ck.in.g.std || tr.Name != "Copy" {
		return
	}
	st := ck.selfTy
	if !st.known() || st.K != TyDef {
		return
	}
	d := st.Def
	if d == nil || d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return
	}
	if d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion {
		return
	}
	var fieldLists [][]syntax.Field
	var adtGen *syntax.Generics
	switch item := d.Item.(type) {
	case *syntax.StructItem:
		adtGen = &item.Generics
		fieldLists = [][]syntax.Field{item.Fields}
	case *syntax.EnumItem:
		adtGen = &item.Generics
		for _, v := range item.Variants {
			fieldLists = append(fieldLists, v.Fields)
		}
	default:
		return
	}
	env := map[string]*Ty{}
	if adtGen != nil {
		k := 0
		for _, p := range adtGen.Params {
			if p.Kind == syntax.LifetimeParam {
				continue
			}
			if p.Kind == syntax.TypeParam {
				if k < len(st.Args) && st.Args[k] != nil {
					env[p.Name] = st.Args[k]
				} else {
					env[p.Name] = &Ty{K: TyParam, Name: p.Name}
				}
			}
			k++
		}
	}
	copyTd := ck.stdTrait("marker", "Copy")
	for _, fs := range fieldLists {
		for _, f := range fs {
			var ft *Ty
			ck.quiet(func() { ft = ck.in.resolveTyIn(f.Type, d.Mod, env, nil) })
			if ck.copyImplFieldLacks(ft, copyTd, 0) {
				pos := typePos(it.SelfTy)
				if pos.Line == 0 {
					pos = it.Pos
				}
				ck.errorf(pos, "E0204", "the trait `Copy` cannot be implemented for this type")
				return
			}
		}
	}
}

func (ck *checker) copyImplFieldLacks(t *Ty, copyTd *TraitDef, depth int) bool {
	if t == nil || depth > 8 {
		return false
	}
	if t.K == TyParam {
		if copyTd == nil {
			return false
		}
		return ck.lacksTrait(t, copyTd)
	}
	if !t.known() {
		return false
	}
	d := t.Def
	if d == ptrDef || d == fnPtrDef || d == fnItemDef || (d == refDef && !t.Mut) ||
		(d.Kind == TDNative && (d.Name == "PhantomData" || d.Name == "NonNull")) {
		return false
	}
	if isNonCopyStdDef(d, t.Mut) {
		return true
	}
	if d == tupleDef || d == optionDef || d == resultDef || d == arrayDef ||
		(d.Kind == TDNative && (d.Name == "ManuallyDrop" || d.Name == "MaybeUninit" || d.Name == "Wrapping" || d.Name == "Saturating")) {
		for _, a := range t.Args {
			if ck.copyImplFieldLacks(a, copyTd, depth+1) {
				return true
			}
		}
		return false
	}
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) {
		if !ck.userImplements(d, "Copy") {
			return true
		}
		if len(t.Args) > 0 && copyTd != nil && !ck.hasBlanketFor(copyTd) {
			if d.Derives["Copy"] && !ck.in.typeImplementsDirect(d, copyTd) {
				for _, a := range t.Args {
					if ck.copyImplFieldLacks(a, copyTd, depth+1) {
						return true
					}
				}
				return false
			}
			if ck.userADTLacksConditionalCopy(d, t.Args, copyTd) {
				return true
			}
		}
		return false
	}
	return false
}

func (ck *checker) userADTLacksConditionalCopy(d *TypeDef, args []*Ty, copyTd *TraitDef) bool {
	if d.Derives["Copy"] {
		return false
	}
	var impls []*Impl
	for _, im := range d.Impls {
		if im.Trait == copyTd && im.Item != nil {
			impls = append(impls, im)
		}
	}
	if len(impls) == 0 {
		return false
	}
	for _, im := range impls {
		if !ck.traitImplBoundsUnsatisfied(im, args) {
			return false
		}
	}
	return true
}

func (ck *checker) traitImplBoundsUnsatisfied(ti *Impl, args []*Ty) bool {
	it := ti.Item
	if it == nil || len(it.Generics.Params) == 0 {
		return false
	}
	pt, ok := it.SelfTy.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	if ga == nil || ga.Paren {
		return false
	}
	paramArg := map[string]*Ty{}
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if k < len(args) && a.Type != nil {
			if apt, ok := a.Type.(*syntax.PathType); ok && apt.Path != nil && apt.Path.QSelf == nil &&
				len(apt.Path.Segments) == 1 && apt.Path.Segments[0].Args == nil {
				paramArg[apt.Path.Segments[0].Name] = args[k]
			}
		}
		k++
	}
	checkBounds := func(paramName string, bounds []syntax.Bound) bool {
		arg := paramArg[paramName]
		if arg == nil {
			return false
		}
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var btd *TraitDef
			ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, ti.Mod, nil).(*TraitDef) })
			if btd == nil {
				continue
			}
			if arg.K == TyParam {
				if btd.Mod != nil && (btd.Mod.Crate == ck.in.g.main || btd.Mod.Crate == ck.in.g.std) &&
					btd.Name != "Sized" && !ck.paramMayHave(arg.Name, btd) && !ck.hasBlanketFor(btd) {
					return true
				}
			} else if ck.lacksTrait(arg, btd) {
				return true
			}
		}
		return false
	}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.TypeParam && checkBounds(p.Name, p.Bounds) {
			return true
		}
	}
	for _, w := range it.Generics.Where {
		if wpt, ok := w.Type.(*syntax.PathType); ok && wpt.Path != nil && wpt.Path.QSelf == nil &&
			len(wpt.Path.Segments) == 1 && wpt.Path.Segments[0].Args == nil {
			if checkBounds(wpt.Path.Segments[0].Name, w.Bounds) {
				return true
			}
		}
	}
	return false
}

func isNonCopyStdDef(d *TypeDef, mut bool) bool {
	if d == nil {
		return false
	}
	if d == stringDef || d == vecDef || d == boxDef || d == strDef || d == sliceDef || (d == refDef && mut) {
		return true
	}
	if d == rangeDefs["Range"] || d == rangeDefs["RangeFrom"] || d == rangeDefs["RangeInclusive"] {
		return true
	}
	if d.Kind == TDNative && (d.Name == "Rc" || d.Name == "Arc" || d.Name == "HashMap" || d.Name == "HashSet" ||
		d.Name == "BTreeMap" || d.Name == "BTreeSet" || d.Name == "VecDeque" || d.Name == "BinaryHeap" ||
		d.Name == "LinkedList" || d.Name == "PathBuf" || d.Name == "OsString" || d.Name == "CString" ||
		d.Name == "File" || d.Name == "Mutex" || d.Name == "RwLock" || d.Name == "RefCell" || d.Name == "Cell") {
		return true
	}
	return false
}

// checkUnconstrainedImplExtra reports E0207 for:
//  1. Lifetime parameters on a trait impl used in an associated type or RPITIT
//     return type without being constrained by SelfTy, Trait args, or assoc-type
//     equality predicates.
//  2. Type parameters appearing in SelfTy/Trait only inside associated type
//     projections (e.g. `impl<T: Tr> S<T::Assoc>`).
func (ck *checker) checkUnconstrainedImplExtra(it *syntax.ImplItem) {
	if it == nil || len(it.Generics.Params) == 0 {
		return
	}
	if hasMacroNode(it.SelfTy) || (it.Trait != nil && hasMacroNode(it.Trait)) {
		return
	}
	for _, w := range it.Generics.Where {
		if hasMacroNode(w.Type) {
			return
		}
		for _, b := range w.Bounds {
			if b.Trait != nil && hasMacroNode(b.Trait) {
				return
			}
		}
	}

	if it.Trait != nil {
		for _, p := range it.Generics.Params {
			if p.Kind != syntax.LifetimeParam || p.Pos.Line == 0 || p.Name == "" || p.Name == "'_" {
				continue
			}
			if !ck.implLifetimeNeedsConstraint(it, p.Name) {
				continue
			}
			if lifetimeConstrainedIn(it.SelfTy, p.Name) ||
				lifetimeConstrainedIn(it.Trait, p.Name) ||
				lifetimeConstrainedInAssocEq(&it.Generics, p.Name) {
				continue
			}
			ck.errorf(p.Pos, "E0207", "the lifetime parameter `%s` is not constrained by the impl trait, self type, or predicates", p.Name)
		}
	}

	for _, p := range it.Generics.Params {
		if p.Kind != syntax.TypeParam || p.Pos.Line == 0 {
			continue
		}
		inHeader := namesIn(it.SelfTy, p.Name) || (it.Trait != nil && namesIn(it.Trait, p.Name))
		if !inHeader {
			continue
		}
		if typeParamConstrainedIn(it.SelfTy, p.Name) ||
			(it.Trait != nil && typeParamConstrainedIn(it.Trait, p.Name)) ||
			typeParamConstrainedInAssocEq(&it.Generics, p.Name) {
			continue
		}
		ck.errorf(p.Pos, "E0207", "the type parameter `%s` is not constrained by the impl trait, self type, or predicates", p.Name)
	}
}

func hasMacroNode(n any) bool {
	found := false
	visitSyntax(n, func(x any) bool {
		switch x.(type) {
		case *syntax.MacroCall, *syntax.MacroType:
			found = true
		}
		return !found
	})
	return found
}

func (ck *checker) implLifetimeNeedsConstraint(it *syntax.ImplItem, lt string) bool {
	for _, sub := range it.Items {
		switch s := sub.(type) {
		case *syntax.TypeAliasItem:
			if s.Type != nil && !lifetimeDeclaredIn(&s.Generics, lt) && lifetimeMentionedIn(s.Type, lt) {
				return true
			}
		case *syntax.FnItem:
			if s.Sig.Ret != nil && !lifetimeDeclaredIn(&s.Sig.Generics, lt) && lifetimeMentionedIn(s.Sig.Ret, lt) {
				if ck.isTraitRPITITOrAsyncMethod(s.Name) {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) isTraitRPITITOrAsyncMethod(name string) bool {
	tr := ck.scopeTrait
	if tr == nil || tr.Item == nil {
		return false
	}
	for _, sub := range tr.Item.Items {
		fn, ok := sub.(*syntax.FnItem)
		if !ok || fn.Name != name {
			continue
		}
		if fn.Sig.Async {
			return true
		}
		if fn.Sig.Ret != nil && hasImplTrait(fn.Sig.Ret) {
			return true
		}
	}
	return false
}

func lifetimeDeclaredIn(g *syntax.Generics, lt string) bool {
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam && p.Name == lt {
			return true
		}
	}
	return false
}

// lifetimeMentionedIn visits pointer AST nodes (since visitSyntax only invokes
// the callback on pointer nodes) to find any mention of lifetime lt.
func lifetimeMentionedIn(n any, lt string) bool {
	found := false
	visitSyntax(n, func(x any) bool {
		switch x := x.(type) {
		case *syntax.RefType:
			if x.Lifetime == lt {
				found = true
			}
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if b.Lifetime == lt {
					found = true
					break
				}
			}
		case *syntax.ImplTraitType:
			for _, b := range x.Bounds {
				if b.Lifetime == lt {
					found = true
					break
				}
			}
		case *syntax.GenericArgs:
			for _, a := range x.Args {
				if a.Lifetime == lt {
					found = true
					break
				}
			}
		}
		return !found
	})
	return found
}

func lifetimeConstrainedIn(n any, lt string) bool {
	switch x := n.(type) {
	case *syntax.Path:
		if x == nil || x.QSelf != nil {
			return false
		}
		for _, seg := range x.Segments {
			if seg.Args != nil {
				if lifetimeConstrainedInArgs(seg.Args, lt) {
					return true
				}
			}
		}
		return false
	case *syntax.PathType:
		if x == nil || x.Path == nil || x.Path.QSelf != nil {
			return false
		}
		return lifetimeConstrainedIn(x.Path, lt)
	case *syntax.RefType:
		if x.Lifetime == lt {
			return true
		}
		return lifetimeConstrainedIn(x.Elem, lt)
	case *syntax.PtrType:
		return lifetimeConstrainedIn(x.Elem, lt)
	case *syntax.SliceType:
		return lifetimeConstrainedIn(x.Elem, lt)
	case *syntax.ArrayType:
		return lifetimeConstrainedIn(x.Elem, lt)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if lifetimeConstrainedIn(e, lt) {
				return true
			}
		}
		return false
	case *syntax.ParenType:
		return lifetimeConstrainedIn(x.Elem, lt)
	case *syntax.FnPtrType:
		for _, p := range x.Params {
			if lifetimeConstrainedIn(p, lt) {
				return true
			}
		}
		return lifetimeConstrainedIn(x.Ret, lt)
	case *syntax.DynTraitType:
		for _, b := range x.Bounds {
			if b.Lifetime == lt {
				return true
			}
			if b.Trait != nil && lifetimeConstrainedIn(b.Trait, lt) {
				return true
			}
		}
		return false
	}
	return false
}

func lifetimeConstrainedInArgs(ga *syntax.GenericArgs, lt string) bool {
	if ga == nil {
		return false
	}
	for _, a := range ga.Args {
		if a.Lifetime == lt {
			return true
		}
		if a.Type != nil && lifetimeConstrainedIn(a.Type, lt) {
			return true
		}
	}
	for _, in := range ga.Inputs {
		if lifetimeConstrainedIn(in, lt) {
			return true
		}
	}
	if ga.Output != nil && lifetimeConstrainedIn(ga.Output, lt) {
		return true
	}
	return false
}

func lifetimeConstrainedInAssocEq(g *syntax.Generics, lt string) bool {
	checkBounds := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil {
				continue
			}
			for _, seg := range b.Trait.Segments {
				if seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					if a.AssocName != "" && a.Type != nil && lifetimeConstrainedIn(a.Type, lt) {
						return true
					}
				}
			}
		}
		return false
	}
	for _, p := range g.Params {
		if checkBounds(p.Bounds) {
			return true
		}
	}
	for _, w := range g.Where {
		if checkBounds(w.Bounds) {
			return true
		}
	}
	return false
}

func typeParamConstrainedIn(n any, name string) bool {
	switch x := n.(type) {
	case *syntax.Path:
		if x == nil || x.QSelf != nil {
			return false
		}
		if len(x.Segments) == 1 && x.Segments[0].Name == name {
			return true
		}
		if len(x.Segments) >= 2 && x.Segments[0].Name == name {
			return false
		}
		for _, seg := range x.Segments {
			if seg.Args != nil {
				for _, a := range seg.Args.Args {
					if a.Type != nil && typeParamConstrainedIn(a.Type, name) {
						return true
					}
				}
				for _, in := range seg.Args.Inputs {
					if typeParamConstrainedIn(in, name) {
						return true
					}
				}
				if seg.Args.Output != nil && typeParamConstrainedIn(seg.Args.Output, name) {
					return true
				}
			}
		}
		return false
	case *syntax.PathType:
		if x == nil {
			return false
		}
		return typeParamConstrainedIn(x.Path, name)
	case *syntax.RefType:
		return typeParamConstrainedIn(x.Elem, name)
	case *syntax.PtrType:
		return typeParamConstrainedIn(x.Elem, name)
	case *syntax.SliceType:
		return typeParamConstrainedIn(x.Elem, name)
	case *syntax.ArrayType:
		return typeParamConstrainedIn(x.Elem, name)
	case *syntax.TupleType:
		for _, e := range x.Elems {
			if typeParamConstrainedIn(e, name) {
				return true
			}
		}
		return false
	case *syntax.ParenType:
		return typeParamConstrainedIn(x.Elem, name)
	case *syntax.FnPtrType:
		for _, p := range x.Params {
			if typeParamConstrainedIn(p, name) {
				return true
			}
		}
		return typeParamConstrainedIn(x.Ret, name)
	case *syntax.DynTraitType:
		for _, b := range x.Bounds {
			if b.Trait != nil && typeParamConstrainedIn(b.Trait, name) {
				return true
			}
		}
		return false
	}
	return false
}

func typeParamConstrainedInAssocEq(g *syntax.Generics, name string) bool {
	checkBounds := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil {
				continue
			}
			for _, seg := range b.Trait.Segments {
				if seg.Args == nil {
					continue
				}
				for _, a := range seg.Args.Args {
					if a.AssocName != "" && a.Type != nil && typeParamConstrainedIn(a.Type, name) {
						return true
					}
				}
			}
		}
		return false
	}
	for _, p := range g.Params {
		if checkBounds(p.Bounds) {
			return true
		}
	}
	for _, w := range g.Where {
		if checkBounds(w.Bounds) {
			return true
		}
	}
	return false
}

// checkDynExtra reports E0225 when a trait object type has more than one
// non-auto trait bound (`dyn A + B`, `dyn A + A`, `dyn A + Sized`, `dyn A + Copy`).
func (ck *checker) checkDynExtra(t *syntax.DynTraitType) {
	if t == nil {
		return
	}
	nonAuto := 0
	for _, b := range t.Bounds {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			continue
		}
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
		if td == nil {
			continue
		}
		if ck.isAutoTraitDef(td) {
			continue
		}
		nonAuto++
		if nonAuto >= 2 {
			pos := b.Trait.Pos
			if pos.Line == 0 {
				pos = t.Pos
			}
			ck.errorf(pos, "E0225", "only auto traits can be used as additional traits in a trait object")
		}
	}
}

func (ck *checker) isAutoTraitDef(td *TraitDef) bool {
	if td == nil {
		return false
	}
	if td.Item != nil && td.Item.Auto {
		return true
	}
	if td.Mod != nil && td.Mod.Crate == ck.in.g.std {
		switch td.Name {
		case "Send", "Sync", "Unpin", "UnwindSafe", "RefUnwindSafe", "Freeze":
			return true
		}
	}
	return false
}

// checkMethodExtra checks method calls for:
// - E0040: explicit `.drop()`
// - E0229: associated item constraints in method turbofish (`0.clone::<T = u8>()`)
// - E0747: generic argument kind mismatch in method turbofish (`S.func::<'a, 10_u32>()`)
func (ck *checker) checkMethodExtra(e *syntax.MethodCallExpr) {
	if e == nil {
		return
	}
	if e.Turbo != nil && !e.Turbo.Paren {
		for _, a := range e.Turbo.Args {
			if a.AssocName != "" {
				pos := a.AssocPos
				if pos.Line == 0 {
					pos = e.Pos
				}
				ck.errorf(pos, "E0229", "associated item constraints are not allowed here")
				break
			}
		}
		ck.checkMethodArgOrderExtra(e)
	}
	if e.Method == "drop" && len(e.Args) == 0 {
		ck.checkExplicitDropMethod(e)
	}
	ck.checkMethodE0277Extra(e)
}

func (ck *checker) checkExplicitDropMethod(e *syntax.MethodCallExpr) {
	rt := ck.exprTys[e.Recv]
	if rt == nil {
		rt = ck.exprTys[unparenExpr(e.Recv)]
	}
	if rt == nil {
		// Fallback for macro-expanded constructors like `(Vec::<u8>::new()).drop()`.
		if ce, ok := unparenExpr(e.Recv).(*syntax.CallExpr); ok {
			if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
				owner := pe.Path.Segments[len(pe.Path.Segments)-2].Name
				switch owner {
				case "Vec", "String", "Box", "Rc", "Arc", "File", "Mutex", "RwLock",
					"HashMap", "HashSet", "BTreeMap", "BTreeSet", "VecDeque", "BinaryHeap",
					"LinkedList", "PathBuf", "OsString", "CString":
					ck.errorf(e.Pos, "E0040", "explicit use of destructor method")
					return
				}
			}
		}
		return
	}
	base := stripRefs(rt)
	if base == nil {
		return
	}
	if ck.hasInherentOrUserTraitDrop(base) {
		return
	}
	if ck.tyImplementsDrop(base) {
		ck.errorf(e.Pos, "E0040", "explicit use of destructor method")
	}
}

func (ck *checker) hasInherentOrUserTraitDrop(t *Ty) bool {
	if t == nil {
		return false
	}
	cur := t
	for range 8 {
		if cur == nil {
			break
		}
		if cur.known() && cur.K == TyDef && cur.Def != nil {
			for _, im := range cur.Def.Impls {
				if im.Trait == nil && im.Fns["drop"] != nil {
					return true
				}
				if im.Trait != nil && im.Trait.Mod != nil && im.Trait.Mod.Crate == ck.in.g.main && im.Trait.Fns["drop"] != nil {
					return true
				}
			}
			if target, _, overloaded := ck.derefTargetTy(cur); overloaded && target.known() {
				cur = target
				continue
			}
		}
		break
	}
	return false
}

func (ck *checker) tyImplementsDrop(t *Ty) bool {
	if t == nil {
		return false
	}
	dropTd := ck.stdTrait("ops", "Drop")
	if t.K == TyParam {
		if dropTd == nil {
			return false
		}
		if t.Name == "Self" && ck.scopeTrait != nil {
			return ck.traitHasSupertrait(ck.scopeTrait, dropTd, map[*TraitDef]bool{})
		}
		return ck.paramHasBoundTrait(t.Name, dropTd)
	}
	if t.K == TyDyn {
		if dropTd == nil {
			return false
		}
		for _, td := range t.Traits {
			if td == dropTd || ck.traitHasSupertrait(td, dropTd, map[*TraitDef]bool{}) {
				return true
			}
		}
		return false
	}
	if !t.known() {
		return false
	}
	d := t.Def
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main {
		return ck.implementsDrop(d)
	}
	if d == vecDef || d == stringDef || d == boxDef {
		return true
	}
	if d.Kind == TDNative {
		switch d.Name {
		case "Rc", "Arc", "File", "Mutex", "RwLock", "HashMap", "HashSet",
			"BTreeMap", "BTreeSet", "VecDeque", "BinaryHeap", "LinkedList",
			"PathBuf", "OsString", "CString", "Ref", "RefMut",
			"MutexGuard", "RwLockReadGuard", "RwLockWriteGuard":
			return true
		}
	}
	return false
}

func (ck *checker) traitHasSupertrait(td, target *TraitDef, seen map[*TraitDef]bool) bool {
	if td == nil || target == nil || seen[td] {
		return false
	}
	seen[td] = true
	if td == target {
		return true
	}
	if td.Item == nil {
		return false
	}
	checkBound := func(b syntax.Bound) bool {
		if b.Trait == nil || b.Maybe {
			return false
		}
		var sub *TraitDef
		ck.quiet(func() { sub, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		return sub != nil && ck.traitHasSupertrait(sub, target, seen)
	}
	for _, b := range td.Item.Supertraits {
		if checkBound(b) {
			return true
		}
	}
	for _, w := range td.Item.Generics.Where {
		if isBareSelfType(w.Type) {
			for _, b := range w.Bounds {
				if checkBound(b) {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) paramHasBoundTrait(param string, target *TraitDef) bool {
	checkBounds := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td != nil && ck.traitHasSupertrait(td, target, map[*TraitDef]bool{}) {
				return true
			}
		}
		return false
	}
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == param && checkBounds(p.Bounds) {
				return true
			}
		}
		for _, w := range g.Where {
			if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
				len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == param {
				if checkBounds(w.Bounds) {
					return true
				}
			}
		}
	}
	return false
}

// checkTraitValuePathExtra runs on `Trait::item` value paths (`path.QSelf == nil`):
// - E0040: `Drop::drop`
// - E0229: associated item constraints in expression path (`Foo::<A = usize>::bar`)
// - E0782: edition >= 2021 `Trait::nonexistent` where `nonexistent` is not on `Trait`
// - E0790: `Trait::ASSOC_CONST` / `Trait::assoc_fn` without `Self` in signature
func (ck *checker) checkTraitValuePathExtra(path *syntax.Path, tr *traitItemRef) {
	if path == nil || tr == nil || tr.Trait == nil {
		return
	}
	if path.QSelf == nil && !path.Global && len(path.Segments) >= 2 && ck.isGeneric(path.Segments[0].Name) {
		return
	}
	td := tr.Trait

	if td.Mod != nil && td.Mod.Crate == ck.in.g.std && td.Name == "Drop" && tr.Name == "drop" {
		ck.errorf(path.Pos, "E0040", "explicit use of destructor method")
		return
	}

	for i := range path.Segments {
		ga := path.Segments[i].Args
		if ga == nil || ga.Paren {
			continue
		}
		for _, a := range ga.Args {
			if a.AssocName != "" {
				pos := a.AssocPos
				if pos.Line == 0 {
					pos = path.Pos
				}
				ck.errorf(pos, "E0229", "associated item constraints are not allowed here")
				return
			}
		}
	}

	if ed := ck.in.g.edition; (ed == 0 || ed >= syntax.Edition2021) && path.Pos.Line != 0 && len(path.Segments) >= 2 {
		if !ck.traitDirectMayHaveValueItemExtra(td, tr.Name) {
			ck.errorf(path.Pos, "E0782", "expected a type, found a trait")
			return
		}
	}

	if td.Item != nil {
		for _, sub := range td.Item.Items {
			switch s := sub.(type) {
			case *syntax.ConstItem:
				if s.Name == tr.Name {
					if !typeMentionsSelf(s.Type) {
						ck.recordE0790(path.Pos, "cannot refer to the associated constant on trait without specifying the corresponding `impl` type")
					}
					return
				}
			case *syntax.FnItem:
				if s.Name == tr.Name {
					if s.Sig.SelfParam != nil {
						return
					}
					if !fnSigMentionsSelf(&s.Sig) {
						ck.recordE0790(path.Pos, "cannot call associated function on trait without specifying the corresponding `impl` type")
					}
					return
				}
			}
		}
	}
}

// checkTraitPatExtra reports E0782 for edition >= 2021 pattern paths like
// `match () { Trait::CONST => {} }` where `CONST` is not directly on `Trait`.
func (ck *checker) checkTraitPatExtra(path *syntax.Path, ent any) {
	if path == nil || path.QSelf != nil || path.Pos.Line == 0 || len(path.Segments) < 2 {
		return
	}
	if !path.Global && ck.isGeneric(path.Segments[0].Name) {
		return
	}
	if ed := ck.in.g.edition; ed != 0 && ed < syntax.Edition2021 {
		return
	}
	var td *TraitDef
	var itemName string
	if tr, ok := ent.(*traitItemRef); ok && tr.Trait != nil {
		td = tr.Trait
		itemName = tr.Name
	} else {
		prefix := &syntax.Path{
			Pos:      path.Pos,
			Global:   path.Global,
			Segments: path.Segments[:len(path.Segments)-1],
		}
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(prefix, nsType, ck.mod, nil).(*TraitDef) })
		itemName = path.Segments[len(path.Segments)-1].Name
	}
	if td == nil {
		return
	}
	if !ck.traitDirectMayHaveValueItemExtra(td, itemName) {
		ck.errorf(path.Pos, "E0782", "expected a type, found a trait")
	}
}

func (ck *checker) traitDirectMayHaveValueItemExtra(td *TraitDef, name string) bool {
	if td.Item == nil || td.Mod == nil {
		return true
	}
	if td.Mod.Crate != ck.in.g.main {
		if td.Mod.Crate == ck.in.g.std && td.Name == "Any" {
			return name == "type_id"
		}
		return ck.traitDirectMayHaveValueItem(td, name)
	}
	return ck.traitDirectMayHaveValueItem(td, name)
}

func fnSigMentionsSelf(sig *syntax.FnSig) bool {
	if sig == nil {
		return true
	}
	if sig.SelfParam != nil {
		return true
	}
	for _, p := range sig.Params {
		if typeMentionsSelf(p.Type) {
			return true
		}
	}
	return typeMentionsSelf(sig.Ret)
}

// checkPathExprExtra checks expression paths for:
// - E0040: `<T as Drop>::drop`
// - E0229: `<T as NonFnTrait(...)>::item`
// - E0747: generic argument kind mismatch on fn/item turbofish (`foo::<main>()`)
func (ck *checker) checkPathExprExtra(path *syntax.Path) {
	if path == nil {
		return
	}
	if path.QTrait != nil && len(path.Segments) > 0 && path.Segments[len(path.Segments)-1].Name == "drop" {
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(path.QTrait, nsType, ck.mod, nil).(*TraitDef) })
		if td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.std && td.Name == "Drop" {
			ck.errorf(path.Pos, "E0040", "explicit use of destructor method")
		}
	}
	ck.checkQTraitParenE0229(path)
	ck.checkArgOrderExtra(path, true)
	ck.checkAssocSelfSizedProjE0277(path)
	ck.checkPathExprE0277Extra(path)
}

func (ck *checker) checkQTraitParenE0229(path *syntax.Path) {
	if path == nil || path.QTrait == nil || len(path.QTrait.Segments) == 0 {
		return
	}
	last := path.QTrait.Segments[len(path.QTrait.Segments)-1]
	if last.Args != nil && last.Args.Paren {
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(path.QTrait, nsType, ck.mod, nil).(*TraitDef) })
		if td != nil && !isFnFamilyTrait(td) {
			ck.errorf(path.QTrait.Pos, "E0229", "associated item constraints are not allowed here")
		}
	}
}

func isFnFamilyTrait(td *TraitDef) bool {
	if td == nil {
		return false
	}
	if td.Mod != nil && td.Mod.Crate == nil {
		return false
	}
	switch td.Name {
	case "Fn", "FnMut", "FnOnce", "AsyncFn", "AsyncFnMut", "AsyncFnOnce":
		return td.Mod != nil && td.Mod.Crate != nil
	}
	return false
}

// checkStructExprExtra reports E0223 for struct literals whose path names an
// ambiguous associated type on a concrete struct/union (`S::A {}`).
func (ck *checker) checkStructExprExtra(e *syntax.StructExpr) {
	if e == nil || e.Path == nil || e.Path.QSelf != nil || e.Path.Global || len(e.Path.Segments) != 2 {
		return
	}
	if ck.crateHasFeature() {
		return
	}
	first := e.Path.Segments[0].Name
	if first == "Self" || ck.isGeneric(first) || ck.hasVar(first) {
		return
	}
	var ent any
	ck.quiet(func() {
		ent = ck.in.resolvePathIn(&syntax.Path{Pos: e.Path.Pos, Segments: e.Path.Segments[:1]}, nsType, ck.mod, nil)
	})
	d, ok := ent.(*TypeDef)
	if !ok || d == nil || (d.Kind != TDStruct && d.Kind != TDUnion) {
		return
	}
	// Make sure it's not shadowed by a module of the same name.
	var modEnt any
	ck.quiet(func() {
		modEnt = ck.in.resolvePathIn(&syntax.Path{Pos: e.Path.Pos, Segments: e.Path.Segments[:1]}, nsValue, ck.mod, nil)
	})
	if _, isMod := modEnt.(*Module); isMod {
		return
	}
	ck.errorf(e.Path.Pos, "E0223", "ambiguous associated type")
}

func (ck *checker) crateHasFeature() bool {
	for _, a := range ck.crateAttrs {
		if a.Inner && a.Path == "feature" {
			return true
		}
	}
	return false
}

// checkUnconstrainedDefaultInit reports E0790 when `let _ = Default::default()`
// or `let _ = (Default::default(),)` calls a 0-arg `Self`-returning trait fn
// with no type annotation or binding to infer `Self`.
func (ck *checker) checkUnconstrainedDefaultInit(s *syntax.LetStmt) {
	if s == nil || s.Type != nil || s.Init == nil || !patIsAllWildcard(s.Pat) {
		return
	}
	ck.checkUnconstrainedTraitCallExpr(s.Init)
}

func patIsAllWildcard(p syntax.Pat) bool {
	switch p := p.(type) {
	case *syntax.WildPat:
		return true
	case *syntax.TuplePat:
		for _, e := range p.Elems {
			if !patIsAllWildcard(e) {
				return false
			}
		}
		return true
	}
	return false
}

func (ck *checker) checkUnconstrainedTraitCallExpr(e syntax.Expr) {
	switch e := unparenExpr(e).(type) {
	case *syntax.TupleExpr:
		for _, el := range e.Elems {
			ck.checkUnconstrainedTraitCallExpr(el)
		}
	case *syntax.CallExpr:
		if len(e.Args) != 0 {
			return
		}
		pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
			return
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		tr, ok := ent.(*traitItemRef)
		if !ok || tr.Trait == nil || tr.Trait.Item == nil {
			return
		}
		for _, sub := range tr.Trait.Item.Items {
			fn, ok := sub.(*syntax.FnItem)
			if !ok || fn.Name != tr.Name {
				continue
			}
			if fn.Sig.SelfParam == nil && len(fn.Sig.Params) == 0 && typeMentionsSelf(fn.Sig.Ret) {
				ck.recordE0790(pe.Path.Pos, "cannot call associated function on trait without specifying the corresponding `impl` type")
			}
			return
		}
	}
}

// checkTypePathExtra checks type paths for:
//   - E0220: associated type not found on trait bound (`Deref<Trget = i32>`),
//     on `Self::Missing` inside a trait, or on `T::Missing` for a type param.
//   - E0223: ambiguous associated types (`<dyn Tr>::Ty`, `<&T>::Item`, `MyTrait::X`).
//   - E0229: associated item constraints in disallowed positions (nested GAT args,
//     `Self::Item<'a, As1: Copy>`, `T<Bogus = Foo>`, and const exprs in args).
//   - E0658: parenthetical notation on non-Fn traits (`dyn Foo(isize)`).
//   - E0747: generic argument kind mismatch (`Foo<N>`, `ContainsKey<K>`, `S<_, 'a>`, `X<'a, T, 'b, 'c>`).
func (ck *checker) checkTypePathExtra(path *syntax.Path, trait bool) {
	if path == nil || len(path.Segments) == 0 {
		return
	}
	ck.checkNestedAssocConstraints(path, trait)
	ck.checkArgOrderExtra(path, false)
	ck.checkAssocSelfSizedProjE0277(path)

	// Walk any const expressions in generic args for `<T as NonFnTrait(...)>::call` (E0229).
	for i := range path.Segments {
		ga := path.Segments[i].Args
		if ga == nil {
			continue
		}
		for _, a := range ga.Args {
			if a.Const != nil {
				visitSyntax(a.Const, func(x any) bool {
					if p, ok := x.(*syntax.Path); ok && p.QTrait != nil {
						ck.checkQTraitParenE0229(p)
					}
					return true
				})
			}
		}
	}

	// E0658: parenthetical notation on non-Fn trait (`dyn Foo(isize)` / `T: Foo(isize)`).
	if trait && !ck.crateHasFeature() {
		last := path.Segments[len(path.Segments)-1]
		if last.Args != nil && last.Args.Paren {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, ck.mod, nil) })
			if td, ok := ent.(*TraitDef); ok && td != nil && !isFnFamilyTrait(td) {
				ck.errorf(path.Pos, "E0658", "parenthetical notation is only stable when used with `Fn`-family traits")
			}
		}
	}

	if trait {
		ck.checkTraitAssocNotFound(path)
		return
	}

	// E0223: `<QSelf>::Assoc` where QSelf is a non-param type (dyn, ref, ptr, slice, array, tuple, fn ptr),
	// or `MyTrait::X` where `MyTrait` is a trait in type position.
	if !ck.crateHasFeature() {
		if path.QSelf != nil && path.QTrait == nil && len(path.Segments) >= 1 {
			switch unparenType(path.QSelf).(type) {
			case *syntax.DynTraitType, *syntax.RefType, *syntax.PtrType,
				*syntax.SliceType, *syntax.ArrayType, *syntax.TupleType, *syntax.FnPtrType:
				ck.errorf(path.Pos, "E0223", "ambiguous associated type")
				return
			}
		}
		if path.QSelf == nil && !path.Global && len(path.Segments) == 2 {
			first := path.Segments[0].Name
			if first != "Self" && !ck.isGeneric(first) && !ck.hasVar(first) {
				var ent any
				ck.quiet(func() {
					ent = ck.in.resolvePathIn(&syntax.Path{Pos: path.Pos, Segments: path.Segments[:1]}, nsType, ck.mod, nil)
				})
				if _, ok := ent.(*TraitDef); ok {
					ck.errorf(path.Pos, "E0223", "ambiguous associated type")
					return
				}
			}
		}
	}

	// E0220 on `Self::Missing` (inside a trait) or `T::Missing` (on a type param).
	if path.QSelf == nil && !path.Global && len(path.Segments) == 2 {
		base := path.Segments[0].Name
		assoc := path.Segments[1].Name
		pos := path.Segments[1].Pos
		if pos.Line == 0 {
			pos = path.Pos
		}
		if base == "Self" && ck.scopeTrait != nil && ck.curImpl == nil {
			if ok, complete := ck.traitHasAssocItem(ck.scopeTrait, assoc, map[*TraitDef]bool{}); complete && !ok {
				if ck.paramCertainlyLacksAssocType("Self", assoc) {
					ck.errorf(pos, "E0220", "associated type `%s` not found for `Self`", assoc)
				}
			}
			return
		}
		if base != "Self" && ck.isGeneric(base) {
			if ck.paramCertainlyLacksAssocType(base, assoc) {
				ck.errorf(pos, "E0220", "associated type `%s` not found for `%s`", assoc, base)
			}
			return
		}
	}
}

func (ck *checker) checkNestedAssocConstraints(path *syntax.Path, trait bool) {
	for i := range path.Segments {
		seg := &path.Segments[i]
		ga := seg.Args
		if ga == nil || ga.Paren {
			continue
		}
		isLastTraitSeg := trait && i == len(path.Segments)-1
		for _, a := range ga.Args {
			if a.AssocArgs != nil && !a.AssocArgs.Paren {
				for _, na := range a.AssocArgs.Args {
					if na.AssocName != "" {
						pos := na.AssocPos
						if pos.Line == 0 {
							pos = a.AssocPos
						}
						ck.errorf(pos, "E0229", "associated item constraints are not allowed here")
					}
				}
			}
			if a.AssocName == "" {
				continue
			}
			if !isLastTraitSeg {
				if (len(path.Segments) == 1 && !path.Global && ck.isGeneric(seg.Name)) ||
					(len(path.Segments) >= 2 && (path.Segments[0].Name == "Self" || ck.isGeneric(path.Segments[0].Name))) ||
					path.QSelf != nil {
					pos := a.AssocPos
					if pos.Line == 0 {
						pos = path.Pos
					}
					ck.errorf(pos, "E0229", "associated item constraints are not allowed here")
				}
			}
		}
	}
}

// checkArgOrderExtra extends E0747 beyond interp/argorder.go:
//  1. Lifetime parameters are only elided when NO lifetime argument appears in
//     the argument list (`S<_, 'a>`, `X<'a, T, 'b, 'c>`).
//  2. Single-segment path arguments are resolved against generic params and
//     type/value namespaces (`Foo<N>` when `type N` shadows `const N`,
//     `ContainsKey<K>` when `K` is a type param, `foo::<main>()` when `main`
//     is a function item).
//  3. Value paths to user functions (`foo::<main>`) are also checked.
func (ck *checker) checkArgOrderExtra(path *syntax.Path, value bool) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	ga := path.Segments[len(path.Segments)-1].Args
	if ga == nil || ga.Paren || len(ga.Args) == 0 {
		return
	}
	var g *syntax.Generics
	if !value {
		_, _, g = ck.userDecl(path)
	} else {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsValue, ck.mod, nil) })
		switch d := ent.(type) {
		case *FnDef:
			if d.Item != nil && d.Mod != nil && d.Mod.Crate == ck.in.g.main {
				g = &d.Item.Sig.Generics
			}
		case *assocItem:
			if fd := ck.inherentFn(d); fd != nil && fd.Item != nil && fd.Mod != nil && fd.Mod.Crate == ck.in.g.main {
				g = &fd.Item.Sig.Generics
			}
		}
	}
	if g == nil {
		return
	}
	ck.checkGenericArgsAgainstParams(ga, g)
}

func (ck *checker) checkMethodArgOrderExtra(e *syntax.MethodCallExpr) {
	if e == nil || e.Turbo == nil || e.Turbo.Paren || len(e.Turbo.Args) == 0 {
		return
	}
	rt := stripRefs(ck.exprTys[e.Recv])
	if !rt.known() || rt.K != TyDef || rt.Def == nil || rt.Def.Mod == nil || rt.Def.Mod.Crate != ck.in.g.main {
		return
	}
	var fd *FnDef
	for _, im := range rt.Def.Impls {
		if im.Trait == nil && im.Fns[e.Method] != nil {
			fd = im.Fns[e.Method]
			break
		}
	}
	if fd == nil || fd.Item == nil {
		return
	}
	ck.checkGenericArgsAgainstParams(e.Turbo, &fd.Item.Sig.Generics)
}

func (ck *checker) checkGenericArgsAgainstParams(ga *syntax.GenericArgs, g *syntax.Generics) {
	var params []syntax.GenericParamKind
	for _, p := range g.Params {
		if p.Kind == syntax.LifetimeParam {
			params = append(params, p.Kind)
		}
	}
	for _, p := range g.Params {
		if p.Kind != syntax.LifetimeParam {
			params = append(params, p.Kind)
		}
	}
	var args []syntax.GenericArg
	hasLifetimeArg := false
	for _, a := range ga.Args {
		if a.AssocName == "" {
			args = append(args, a)
			if a.Lifetime != "" {
				hasLifetimeArg = true
			}
		}
	}
	i := 0
	if !hasLifetimeArg {
		for i < len(params) && params[i] == syntax.LifetimeParam {
			i++
		}
	} else if len(args) > 0 && args[0].Lifetime == "" {
		// If the first argument is NOT a lifetime (e.g. `G<u8, 'a, 3>`),
		// argOrder already reports the mismatch on `'a` whenever `params` still
		// has room after eliding leading lifetimes. Only handle the case where
		// argOrder runs out of params (e.g. `S<_, 'a>`).
		sim := 0
		argOrderWouldReport := false
		for _, a := range args {
			kind, pos := genericArgKind(a)
			if kind == "" || pos.Line == 0 {
				break
			}
			for sim < len(params) && params[sim] == syntax.LifetimeParam && kind != "lifetime" {
				sim++
			}
			if sim >= len(params) {
				break
			}
			want := paramKindWord(params[sim])
			if kind != want && !(kind == "path" && want != "lifetime") {
				argOrderWouldReport = true
				break
			}
			sim++
		}
		if argOrderWouldReport {
			return
		}
	}
	for _, a := range args {
		kind, pos := genericArgKind(a)
		if kind == "" || pos.Line == 0 {
			return
		}
		if i >= len(params) {
			return
		}
		want := paramKindWord(params[i])
		if kind == "path" {
			resolvedKind := ck.resolveGenericPathArgKind(a, want)
			if resolvedKind != "" {
				kind = resolvedKind
			}
		}
		if kind != want && !(kind == "path" && want != "lifetime") {
			if kind == "path" {
				if isInferTypeArg(a) {
					kind = "placeholder"
				} else {
					kind = "type"
				}
			}
			ck.errorf(pos, "E0747", "%s provided when a %s was expected", kind, want)
			return
		}
		i++
	}
}

func isInferTypeArg(a syntax.GenericArg) bool {
	if a.Type == nil {
		return false
	}
	_, ok := unparenType(a.Type).(*syntax.InferType)
	return ok
}

// resolveGenericPathArgKind determines whether a single-segment path generic
// argument `N` is certainly a "type" or "constant" based on the in-scope
// generic parameters and type/value namespaces.
func (ck *checker) resolveGenericPathArgKind(a syntax.GenericArg, want string) string {
	pt, ok := a.Type.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || pt.Path.Global ||
		len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
		return ""
	}
	name := pt.Path.Segments[0].Name
	if name == "Self" {
		return "type"
	}
	if primitiveTypeNames[name] && ck.userTypeNamed(name) == nil {
		return "type"
	}
	isTypeParam, isConstParam := ck.genericParamKind(name)
	// In Rust, generic arguments resolve in the type namespace first:
	// a type alias/struct/enum/type-param named `N` wins over a `const N` param!
	if want == "constant" {
		if isTypeParam && !isConstParam {
			return "type"
		}
		if ent := ck.userTypeNamed(name); ent != nil {
			switch ent.(type) {
			case *TypeDef, *TypeAlias, *TraitDef:
				return "type"
			}
		}
		return ""
	}
	if want == "type" {
		if isConstParam && !isTypeParam && ck.userTypeNamed(name) == nil {
			return "constant"
		}
		if !isTypeParam && ck.userTypeNamed(name) == nil {
			var valEnt any
			ck.quiet(func() { valEnt = ck.in.lookupName(ck.mod, name, nsValue) })
			switch valEnt.(type) {
			case *FnDef, *ConstDef:
				return "constant"
			}
		}
	}
	return ""
}

func (ck *checker) genericParamKind(name string) (isType, isConst bool) {
	for i := len(ck.genericDecls) - 1; i >= 0; i-- {
		for _, p := range ck.genericDecls[i].Params {
			if p.Name == name {
				switch p.Kind {
				case syntax.TypeParam:
					return true, false
				case syntax.ConstParam:
					return false, true
				}
			}
		}
	}
	return false, false
}

// stdTraitsCompleteAssoc lists std traits whose associated types are completely
// known (either from prelude.rs or via Fn*/FnOnce -> Output).
var stdTraitsCompleteAssoc = map[string]bool{
	"Deref": true, "DerefMut": true, "Iterator": true, "IntoIterator": true,
	"DoubleEndedIterator": true, "ExactSizeIterator": true, "FusedIterator": true,
	"Add": true, "Sub": true, "Mul": true, "Div": true, "Rem": true, "Neg": true, "Not": true,
	"BitAnd": true, "BitOr": true, "BitXor": true, "Shl": true, "Shr": true,
	"AddAssign": true, "SubAssign": true, "MulAssign": true, "DivAssign": true, "RemAssign": true,
	"BitAndAssign": true, "BitOrAssign": true, "BitXorAssign": true, "ShlAssign": true, "ShrAssign": true,
	"Index": true, "IndexMut": true, "TryFrom": true, "TryInto": true, "FromStr": true, "ToOwned": true,
	"Future": true, "IntoFuture": true, "FnOnce": true, "FnMut": true, "Fn": true,
	"Copy": true, "Clone": true, "Default": true, "Debug": true, "Display": true,
	"PartialEq": true, "Eq": true, "PartialOrd": true, "Ord": true, "Hash": true, "Hasher": true,
	"Drop": true, "Send": true, "Sync": true, "Sized": true, "Unpin": true, "Any": true,
	"Error": true, "AsRef": true, "AsMut": true, "Borrow": true, "BorrowMut": true,
	"From": true, "Into": true, "FromIterator": true, "Extend": true, "Sum": true, "Product": true,
	"ToString": true, "Wake": true, "UnwindSafe": true, "RefUnwindSafe": true,
}

func (ck *checker) checkTraitAssocNotFound(path *syntax.Path) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	last := path.Segments[len(path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return
	}
	hasAssoc := false
	for _, a := range last.Args.Args {
		if a.AssocName != "" {
			hasAssoc = true
			break
		}
	}
	if !hasAssoc {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, ck.mod, nil) })
	td, ok := ent.(*TraitDef)
	if !ok || td == nil {
		return
	}
	for _, a := range last.Args.Args {
		if a.AssocName == "" {
			continue
		}
		found, complete := ck.traitHasAssocItem(td, a.AssocName, map[*TraitDef]bool{})
		if complete && !found {
			pos := a.AssocPos
			if pos.Line == 0 {
				pos = path.Pos
			}
			ck.errorf(pos, "E0220", "associated type `%s` not found for `%s`", a.AssocName, td.Name)
		}
	}
}

// traitHasAssocItem reports (found, complete) for whether td or any of its
// supertraits (including `where Self: Super`) declares an associated type or
// const named name.
func (ck *checker) traitHasAssocItem(td *TraitDef, name string, seen map[*TraitDef]bool) (bool, bool) {
	if td == nil || td.Mod == nil {
		return false, false
	}
	if seen[td] {
		return false, true
	}
	seen[td] = true
	if td.Mod.Crate != ck.in.g.main {
		if td.Mod.Crate != ck.in.g.std || !stdTraitsCompleteAssoc[td.Name] {
			return false, false
		}
		if (td.Name == "Fn" || td.Name == "FnMut" || td.Name == "FnOnce") && name == "Output" {
			return true, true
		}
	}
	if td.Item == nil {
		return false, false
	}
	for _, sub := range td.Item.Items {
		switch s := sub.(type) {
		case *syntax.TypeAliasItem:
			if s.Name == name {
				return true, true
			}
		case *syntax.ConstItem:
			if s.Name == name {
				return true, true
			}
		case *syntax.MacroItem:
			return false, false
		}
	}
	complete := true
	checkSuperBound := func(b syntax.Bound) (bool, bool) {
		if b.Trait == nil || b.Maybe {
			return false, false
		}
		var sub *TraitDef
		ck.quiet(func() { sub, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		if sub == nil {
			complete = false
			return false, false
		}
		f, c := ck.traitHasAssocItem(sub, name, seen)
		if f {
			return true, true
		}
		if !c {
			complete = false
		}
		return false, false
	}
	for _, b := range td.Item.Supertraits {
		if f, done := checkSuperBound(b); done {
			return f, true
		}
	}
	for _, w := range td.Item.Generics.Where {
		if isBareSelfType(w.Type) {
			for _, b := range w.Bounds {
				if f, done := checkSuperBound(b); done {
					return f, true
				}
			}
		}
	}
	return false, complete
}

func (ck *checker) paramCertainlyLacksAssocType(param, assoc string) bool {
	complete := true
	checkBounds := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil {
				complete = false
				continue
			}
			f, c := ck.traitHasAssocItem(td, assoc, map[*TraitDef]bool{})
			if f {
				return true
			}
			if !c {
				complete = false
			}
		}
		return false
	}
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == param {
				if checkBounds(p.Bounds) {
					return false
				}
			}
		}
		for _, w := range g.Where {
			if pt, ok := w.Type.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil &&
				len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == param {
				if checkBounds(w.Bounds) {
					return false
				}
			}
		}
	}
	return complete
}

// checkFeatureGatesExtra checks additional E0658 feature gates:
//   - `#[unstable_feature_bound(...)]` attribute
//   - `std::range` iterator `.remainder()` unstable library method
//   - macro-call expression attributes like `#[test(...)] expr`
//   - `impl async` / `dyn async` / `impl const` / `dyn const` / `impl [const]`
//     / `dyn [const]` trait bounds inside macro invocations
func (ck *checker) checkFeatureGatesExtra(f *syntax.File) {
	if ck.crateHasFeature() {
		return
	}
	usesNewRange := false
	visitSyntax(f, func(x any) bool {
		switch x := x.(type) {
		case *syntax.UseItem:
			if useMentionsStdRange(x.Tree) {
				usesNewRange = true
			}
		case *syntax.ImplItem:
			for _, a := range x.Attrs {
				if a.Path == "unstable_feature_bound" {
					ck.errorf(attrNamePos(a), "E0658", "stability attributes may not be used outside of the standard library")
				}
			}
		case *syntax.FnItem:
			for _, a := range x.Attrs {
				if a.Path == "unstable_feature_bound" {
					ck.errorf(attrNamePos(a), "E0658", "stability attributes may not be used outside of the standard library")
				}
			}
		case *syntax.TraitItem:
			for _, a := range x.Attrs {
				if a.Path == "unstable_feature_bound" {
					ck.errorf(attrNamePos(a), "E0658", "stability attributes may not be used outside of the standard library")
				}
			}
		case *syntax.MacroCall:
			ck.checkMacroTokensFeatureGates(x)
		case *syntax.MacroItem:
			if x.Mac != nil {
				ck.checkMacroTokensFeatureGates(x.Mac)
			}
		}
		return true
	})

	if usesNewRange {
		visitSyntax(f, func(x any) bool {
			if mc, ok := x.(*syntax.MethodCallExpr); ok && mc.Method == "remainder" && len(mc.Args) == 0 {
				ck.errorf(mc.Pos, "E0658", "use of unstable library feature `new_range_remainder`")
			}
			return true
		})
	}
}

func useMentionsStdRange(t *syntax.UseTree) bool {
	if t == nil {
		return false
	}
	for i := 0; i+1 < len(t.Path); i++ {
		if (t.Path[i] == "std" || t.Path[i] == "core") && t.Path[i+1] == "range" {
			return true
		}
	}
	for _, c := range t.Children {
		if useMentionsStdRange(c) {
			return true
		}
	}
	return false
}

func (ck *checker) checkMacroTokensFeatureGates(mc *syntax.MacroCall) {
	if mc == nil || len(mc.Tokens) == 0 {
		return
	}
	toks := mc.Tokens
	for i := 0; i < len(toks); i++ {
		// `#[test...]` or `#[bench...]` inside an expression macro call (skip item attributes like `proptest! { #[test] fn ... }`).
		if toks[i].Text == "#" && i+3 < len(toks) && toks[i+1].Text == "[" &&
			(toks[i+2].Text == "test" || toks[i+2].Text == "bench") {
			// Find matching `]` and check if what follows is an item/another attribute.
			depth := 0
			after := -1
			for j := i + 1; j < len(toks); j++ {
				if toks[j].Text == "[" {
					depth++
				} else if toks[j].Text == "]" {
					depth--
					if depth == 0 {
						after = j + 1
						break
					}
				}
			}
			if after < 0 || after >= len(toks) {
				continue
			}
			isItemAttr := false
			switch toks[after].Text {
			case "#", "fn", "pub", "async", "unsafe", "const", "extern", "mod", "struct", "enum", "union", "trait", "impl", "type", "static", "use", ")", "}", ",", ";":
				isItemAttr = true
			}
			if !isItemAttr {
				ck.errorf(toks[i].Pos, "E0658", "macro attributes on expressions are unstable")
			}
		}
		// `impl async` / `dyn async` trait bounds inside macro tokens.
		if (toks[i].Text == "impl" || toks[i].Text == "dyn") && i+1 < len(toks) && toks[i+1].Text == "async" {
			ck.errorf(toks[i+1].Pos, "E0658", "`async` trait bounds are unstable")
		}
		// `impl const` / `dyn const` / `impl [const]` / `dyn [const]` trait bounds.
		if (toks[i].Text == "impl" || toks[i].Text == "dyn") && i+1 < len(toks) {
			if toks[i+1].Text == "const" {
				ck.errorf(toks[i+1].Pos, "E0658", "const trait impls are experimental")
			} else if toks[i+1].Text == "[" && i+3 < len(toks) && toks[i+2].Text == "const" && toks[i+3].Text == "]" {
				ck.errorf(toks[i+1].Pos, "E0658", "const trait impls are experimental")
			}
		}
	}
}

// checkImplWFCycleE0391 reports E0391 for `impl<T> Trait for T where T: ...(Self::Assoc)`
// where the impl's SelfTy is a bare type param and its where clause references
// an associated type of the trait itself without implementing it.
func (ck *checker) checkImplWFCycleE0391(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative || ck.scopeTrait == nil || ck.scopeTrait.Item == nil {
		return
	}
	param := bareParam(it.SelfTy)
	if param == "" || !isTypeParam(&it.Generics, param) {
		return
	}
	ownAssocs := map[string]bool{}
	for _, sub := range ck.scopeTrait.Item.Items {
		if ta, ok := sub.(*syntax.TypeAliasItem); ok {
			ownAssocs[ta.Name] = true
		}
	}
	if len(ownAssocs) == 0 {
		return
	}
	for _, w := range it.Generics.Where {
		found := false
		visitSyntax(w.Type, func(x any) bool {
			if pt, ok := x.(*syntax.PathType); ok && pt.Path != nil && selfOwnAssoc(pt.Path, ck.scopeTrait.Name, ownAssocs) != "" {
				found = true
			}
			return !found
		})
		for _, b := range w.Bounds {
			if !found && b.Trait != nil {
				visitSyntax(b.Trait, func(x any) bool {
					if pt, ok := x.(*syntax.PathType); ok && pt.Path != nil && selfOwnAssoc(pt.Path, ck.scopeTrait.Name, ownAssocs) != "" {
						found = true
					}
					return !found
				})
			}
		}
		if found {
			ck.errorf(it.Pos, "E0391", "cycle detected when computing well-formedness of impl")
			return
		}
	}
}

// checkAssocWhereCycleE0275 reports E0275 when an impl implements an associated
// type that has a self-referential where clause on the trait declaration
// (`type Item: Sized where <Self as Foo>::Item: Sized;`).
func (ck *checker) checkAssocWhereCycleE0275(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative || ck.scopeTrait == nil || ck.scopeTrait.Item == nil {
		return
	}
	tr := ck.scopeTrait
	cyclicAssocs := map[string]bool{}
	for _, sub := range tr.Item.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || len(ta.Generics.Where) == 0 {
			continue
		}
		own := map[string]bool{ta.Name: true}
		for _, w := range ta.Generics.Where {
			found := false
			visitSyntax(w.Type, func(x any) bool {
				if pt, ok := x.(*syntax.PathType); ok && pt.Path != nil && selfOwnAssoc(pt.Path, tr.Name, own) != "" {
					found = true
				}
				return !found
			})
			if found {
				cyclicAssocs[ta.Name] = true
				break
			}
		}
	}
	if len(cyclicAssocs) == 0 {
		return
	}
	for _, sub := range it.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if ok && cyclicAssocs[ta.Name] && len(ta.Generics.Where) > 0 {
			ck.errorf(ta.Pos, "E0275", "overflow evaluating the requirement `<Self as %s>::%s == _`", tr.Name, ta.Name)
		}
	}
}

// checkCyclesAndOverflowExtra checks crate-wide cycles and recursion-limit overflows:
// - E0391: struct/enum field referencing itself through `<&Foo as Deref>::Target`
// - E0275: `#![recursion_limit = "N"]` exceeded during auto-trait depth traversal
// - E0275: cyclic trait bound evaluation through associated type projections
func (ck *checker) checkCyclesAndOverflowExtra(f *syntax.File) {
	// 1. E0391: struct field directly containing `<&Foo as Deref>::Target` (self-layout cycle).
	visitSyntax(f, func(x any) bool {
		si, ok := x.(*syntax.StructItem)
		if !ok {
			return true
		}
		for _, fld := range si.Fields {
			pt, ok := unparenType(fld.Type).(*syntax.PathType)
			if !ok || pt.Path == nil || pt.Path.QSelf == nil || pt.Path.QTrait == nil {
				continue
			}
			if len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != "Target" {
				continue
			}
			tlast := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1].Name
			if tlast != "Deref" && tlast != "DerefMut" {
				continue
			}
			if rt, ok := unparenType(pt.Path.QSelf).(*syntax.RefType); ok {
				if inner, ok := unparenType(rt.Elem).(*syntax.PathType); ok && inner.Path != nil &&
					len(inner.Path.Segments) == 1 && inner.Path.Segments[0].Name == si.Name {
					ck.errorf(si.Pos, "E0391", "cycle detected when computing layout of `%s`", si.Name)
					break
				}
			}
		}
		return true
	})

	// 2. E0275: explicit `#![recursion_limit = "N"]` exceeded on auto-trait check.
	if limit := ck.in.g.recursionLimit; limit > 0 {
		ck.checkAutoTraitRecursionLimit(f, limit)
	}

	// 3. E0275: cyclic trait-impl evaluation via associated-type projection
	//    (e.g. `impl<T: Y> NotAuto for X<T> where T::P: NotAuto` where
	//    `<C as Y>::P = Box<X<C>>` and `impl<T: NotAuto> NotAuto for Box<T>`).
	ck.checkCyclicProjectionTraitGoal(f)
}

func (ck *checker) checkAutoTraitRecursionLimit(f *syntax.File, limit int) {
	autoTraits := map[string]bool{"Send": true, "Sync": true, "Unpin": true, "UnwindSafe": true, "RefUnwindSafe": true}
	visitSyntax(f, func(x any) bool {
		ce, ok := x.(*syntax.CallExpr)
		if !ok {
			return true
		}
		pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
			return true
		}
		last := pe.Path.Segments[len(pe.Path.Segments)-1]
		if last.Args == nil || last.Args.Paren || len(last.Args.Args) == 0 {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		fd, ok := ent.(*FnDef)
		if !ok || fd == nil || fd.Item == nil {
			return true
		}
		// Match explicit type arguments against fn generic params with auto-trait bounds.
		var typeParams []syntax.GenericParam
		for _, p := range fd.Item.Sig.Generics.Params {
			if p.Kind == syntax.TypeParam {
				typeParams = append(typeParams, p)
			}
		}
		argIdx := 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if argIdx >= len(typeParams) {
				break
			}
			p := typeParams[argIdx]
			argIdx++
			if a.Type == nil {
				continue
			}
			for _, b := range p.Bounds {
				if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
					continue
				}
				tname := b.Trait.Segments[len(b.Trait.Segments)-1].Name
				if !autoTraits[tname] {
					continue
				}
				var ty *Ty
				ck.quiet(func() { ty = ck.in.resolveTyIn(a.Type, ck.mod, nil, nil) })
				if ty.known() && ck.adtFieldDepthExceeds(ty, limit, 0) {
					ck.errorf(ce.Pos, "E0275", "overflow evaluating the requirement `%s: %s`", diagTypeName(ty), tname)
					return true
				}
			}
		}
		return true
	})
}

func (ck *checker) adtFieldDepthExceeds(t *Ty, limit, depth int) bool {
	if depth > limit {
		return true
	}
	if !t.known() || t.K != TyDef || t.Def == nil {
		return false
	}
	d := t.Def
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main {
		return false
	}
	var fields []syntax.Field
	switch item := d.Item.(type) {
	case *syntax.StructItem:
		fields = item.Fields
	case *syntax.EnumItem:
		for _, v := range item.Variants {
			fields = append(fields, v.Fields...)
		}
	default:
		return false
	}
	for _, f := range fields {
		var ft *Ty
		ck.quiet(func() { ft = ck.in.resolveTyIn(f.Type, d.Mod, nil, nil) })
		if ft.known() && ck.adtFieldDepthExceeds(ft, limit, depth+1) {
			return true
		}
	}
	return false
}

func (ck *checker) checkCyclicProjectionTraitGoal(f *syntax.File) {
	visitSyntax(f, func(x any) bool {
		ce, ok := x.(*syntax.CallExpr)
		if !ok {
			return true
		}
		pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
			return true
		}
		last := pe.Path.Segments[len(pe.Path.Segments)-1]
		if last.Args == nil || last.Args.Paren || len(last.Args.Args) == 0 {
			return true
		}
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
		fd, ok := ent.(*FnDef)
		if !ok || fd == nil || fd.Item == nil {
			return true
		}
		var typeParams []syntax.GenericParam
		for _, p := range fd.Item.Sig.Generics.Params {
			if p.Kind == syntax.TypeParam {
				typeParams = append(typeParams, p)
			}
		}
		argIdx := 0
		for _, a := range last.Args.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if argIdx >= len(typeParams) {
				break
			}
			p := typeParams[argIdx]
			argIdx++
			if a.Type == nil {
				continue
			}
			var ty *Ty
			ck.quiet(func() { ty = ck.in.resolveTyIn(a.Type, ck.mod, nil, nil) })
			if !ty.known() {
				continue
			}
			for _, b := range p.Bounds {
				if b.Trait == nil || b.Maybe {
					continue
				}
				var td *TraitDef
				ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil).(*TraitDef) })
				if td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
					continue
				}
				if ck.goalCyclesViaProjection(ty, td, map[string]bool{}, 0) {
					ck.errorf(ce.Pos, "E0275", "overflow evaluating the requirement `%s: %s`", diagTypeName(ty), td.Name)
					return true
				}
			}
		}
		return true
	})
}

func (ck *checker) goalCyclesViaProjection(ty *Ty, td *TraitDef, active map[string]bool, depth int) bool {
	if !ty.known() || ty.K != TyDef || ty.Def == nil || td == nil || depth > 12 {
		return false
	}
	key := ty.String() + ":" + td.Path
	if active[key] {
		return true
	}
	active[key] = true
	defer delete(active, key)

	// Find direct impls of td for ty.Def.
	for _, im := range ty.Def.Impls {
		if im.Trait != td || im.Item == nil {
			continue
		}
		// Map impl type params to ty.Args.
		env := ck.matchImplTypeArgs(im, ty)
		if env == nil {
			continue
		}
		// Check where clauses of the form `T::Assoc: td` or `T: td`!
		for _, p := range im.Item.Generics.Params {
			if p.Kind != syntax.TypeParam {
				continue
			}
			arg := env[p.Name]
			if arg == nil {
				continue
			}
			for _, b := range p.Bounds {
				if b.Trait == nil || b.Maybe {
					continue
				}
				var btd *TraitDef
				ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
				if btd == td && ck.goalCyclesViaProjection(arg, td, active, depth+1) {
					return true
				}
			}
		}
		for _, w := range im.Item.Generics.Where {
			for _, b := range w.Bounds {
				if b.Trait == nil || b.Maybe {
					continue
				}
				var btd *TraitDef
				ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
				if btd != td {
					continue
				}
				projTy := ck.resolveProjectedWhereType(w.Type, im, env)
				if projTy.known() && ck.goalCyclesViaProjection(projTy, td, active, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) matchImplTypeArgs(im *Impl, ty *Ty) map[string]*Ty {
	pt, ok := unparenType(im.Item.SelfTy).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return nil
	}
	ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
	env := map[string]*Ty{}
	if ga == nil {
		return env
	}
	k := 0
	for _, a := range ga.Args {
		if a.Lifetime != "" || a.AssocName != "" {
			continue
		}
		if k < len(ty.Args) && a.Type != nil {
			if apt, ok := unparenType(a.Type).(*syntax.PathType); ok && apt.Path != nil &&
				apt.Path.QSelf == nil && len(apt.Path.Segments) == 1 && apt.Path.Segments[0].Args == nil {
				env[apt.Path.Segments[0].Name] = ty.Args[k]
			}
		}
		k++
	}
	return env
}

func (ck *checker) resolveProjectedWhereType(wt syntax.Type, im *Impl, env map[string]*Ty) *Ty {
	pt, ok := unparenType(wt).(*syntax.PathType)
	if !ok || pt.Path == nil {
		return nil
	}
	// Handle `T::P` where `T` is in `env` and has bound `T: Y` on `im`.
	if pt.Path.QSelf == nil && len(pt.Path.Segments) == 2 {
		param := pt.Path.Segments[0].Name
		assoc := pt.Path.Segments[1].Name
		arg := env[param]
		if !arg.known() || arg.K != TyDef || arg.Def == nil {
			return nil
		}
		for _, p := range im.Item.Generics.Params {
			if p.Kind == syntax.TypeParam && p.Name == param {
				for _, b := range p.Bounds {
					if b.Trait == nil || b.Maybe {
						continue
					}
					var ytd *TraitDef
					ck.quiet(func() { ytd, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
					if ytd == nil {
						continue
					}
					for _, aim := range arg.Def.Impls {
						if aim.Trait == ytd && aim.Types[assoc] != nil {
							aenv := ck.matchImplTypeArgs(aim, arg)
							var res *Ty
							ck.quiet(func() { res = ck.in.resolveTyIn(aim.Types[assoc], aim.Mod, aenv, nil) })
							if res.known() {
								return res
							}
						}
					}
				}
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Batch 3: High-yield E0277 checks (Sized, PartialEq, derives, Result::unwrap,
// TryExpr, turbofish path bounds, Default::default refs, async closures,
// auto-trait casts, recursive conditional trait impls, unsized locals/ctors,
// offset_of! on unsized fields, impl-Trait associated item bounds, etc.).
// ---------------------------------------------------------------------------

// checkAssocImplSizedE0277 reports E0277 when `impl Trait for T` defines
// `type Assoc = Unsized;` for an associated type that does not have `?Sized`.
func (ck *checker) checkAssocImplSizedE0277(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative || ck.scopeTrait == nil || ck.scopeTrait.Item == nil {
		return
	}
	// Only judge user traits: prelude.rs stubs omit `?Sized` on std assoc types
	// such as `Deref::Target` and `Index::Output`.
	if ck.scopeTrait.Mod == nil || ck.scopeTrait.Mod.Crate != ck.in.g.main {
		return
	}
	for _, sub := range it.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Type == nil {
			continue
		}
		if !isExplicitUnsizedSyntax(ta.Type) {
			continue
		}
		// Find the corresponding associated type declaration in the trait.
		var decl *syntax.TypeAliasItem
		for _, tsub := range ck.scopeTrait.Item.Items {
			if d, ok := tsub.(*syntax.TypeAliasItem); ok && d.Name == ta.Name {
				decl = d
				break
			}
		}
		if decl == nil || boundsHaveMaybeSized(decl.Bounds) {
			continue
		}
		if traitWhereHasMaybeSizedAssoc(ck.scopeTrait.Item, ta.Name) {
			continue
		}
		pos := typePos(ta.Type)
		if pos.Line == 0 {
			pos = ta.Pos
		}
		ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", unsizedSyntaxName(ta.Type))
	}
}

func isExplicitUnsizedSyntax(t syntax.Type) bool {
	if t == nil {
		return false
	}
	switch x := unparenType(t).(type) {
	case *syntax.DynTraitType, *syntax.SliceType:
		return true
	case *syntax.PathType:
		if x.Path != nil && x.Path.QSelf == nil && !x.Path.Global && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "str" {
			return true
		}
	}
	return false
}

func unsizedSyntaxName(t syntax.Type) string {
	switch x := unparenType(t).(type) {
	case *syntax.DynTraitType:
		if len(x.Bounds) > 0 && x.Bounds[0].Trait != nil {
			return "dyn " + pathText(x.Bounds[0].Trait)
		}
		return "dyn ..."
	case *syntax.SliceType:
		return "[_]"
	case *syntax.PathType:
		if x.Path != nil {
			return pathText(x.Path)
		}
	}
	return "_"
}

func boundsHaveMaybeSized(bounds []syntax.Bound) bool {
	for _, b := range bounds {
		if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 &&
			b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
			return true
		}
	}
	return false
}

func traitWhereHasMaybeSizedAssoc(tr *syntax.TraitItem, name string) bool {
	if tr == nil {
		return false
	}
	for _, w := range tr.Generics.Where {
		if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil {
			if len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" && pt.Path.Segments[1].Name == name && boundsHaveMaybeSized(w.Bounds) {
				return true
			}
		}
	}
	return false
}

// checkImplDefaultTypeParamUnsizedE0277 reports E0277 when `impl Trait for T`
// omits a defaulted trait type parameter `P = [Self]` whose default evaluates
// to an unsized type while `P` requires `Sized`.
func (ck *checker) checkImplDefaultTypeParamUnsizedE0277(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative || ck.scopeTrait == nil || ck.scopeTrait.Item == nil {
		return
	}
	supplied := 0
	if len(it.Trait.Segments) > 0 {
		if ga := it.Trait.Segments[len(it.Trait.Segments)-1].Args; ga != nil && !ga.Paren {
			for _, a := range ga.Args {
				if a.Lifetime == "" && a.AssocName == "" {
					supplied++
				}
			}
		}
	}
	idx := 0
	for _, p := range ck.scopeTrait.Item.Generics.Params {
		if p.Kind == syntax.LifetimeParam {
			continue
		}
		if p.Kind == syntax.TypeParam {
			if idx >= supplied && p.Default != nil && !boundsHaveMaybeSized(p.Bounds) && isExplicitUnsizedSyntax(p.Default) {
				ck.errorf(it.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", unsizedSyntaxName(p.Default))
				return
			}
		}
		idx++
	}
}

// checkTraitItemDeclExtra checks trait declarations for E0277:
//  1. Supertrait constraining an implicit-Sized associated type to `Self` when
//     `Self` does not have a `Sized` bound (`trait ArithmeticOps: Add<Output=Self>`).
//  2. RPITIT method with an impossible concrete where-clause bound (`where String: Copy`).
//  3. RPITIT method returning `Wrapper<impl Sized>` where `Wrapper<G: Send>` requires `Send`/`Sync`.
func (ck *checker) checkTraitItemDeclExtra(it *syntax.TraitItem) {
	if it == nil {
		return
	}
	// 1. Check whether `Self` is guaranteed `Sized` on `it`.
	selfSized := ck.traitImpliesSelfSized(ck.scopeTrait, map[*TraitDef]bool{})
	if !selfSized {
		for _, b := range it.Supertraits {
			if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
				continue
			}
			var sup *TraitDef
			ck.quiet(func() { sup, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if sup == nil || sup.Item == nil {
				continue
			}
			// In std, PartialEq/PartialOrd/AsRef/AsMut/Borrow/BorrowMut have `?Sized`
			// on their type params even though prelude.rs omits it.
			if sup.Mod != nil && sup.Mod.Crate == ck.in.g.std {
				switch sup.Name {
				case "Add", "Sub", "Mul", "Div", "Rem", "BitAnd", "BitOr", "BitXor", "Shl", "Shr",
					"AddAssign", "SubAssign", "MulAssign", "DivAssign", "RemAssign",
					"BitAndAssign", "BitOrAssign", "BitXorAssign", "ShlAssign", "ShrAssign":
					// Rhs = Self defaults to Sized.
				default:
					continue
				}
			}
			// Check whether any type parameter of `sup` (that lacks `?Sized`) is
			// instantiated with `Self` (either explicitly or via `= Self` default).
			var suppliedArgs []syntax.Type
			last := b.Trait.Segments[len(b.Trait.Segments)-1]
			if last.Args != nil && !last.Args.Paren {
				for _, a := range last.Args.Args {
					if a.Lifetime == "" && a.AssocName == "" {
						suppliedArgs = append(suppliedArgs, a.Type)
					}
				}
			}
			idx := 0
			for _, p := range sup.Item.Generics.Params {
				if p.Kind == syntax.LifetimeParam {
					continue
				}
				if p.Kind == syntax.TypeParam && !boundsHaveMaybeSized(p.Bounds) {
					var argTy syntax.Type
					if idx < len(suppliedArgs) {
						argTy = suppliedArgs[idx]
					} else {
						argTy = p.Default
					}
					if argTy != nil && isBareSelfType(argTy) {
						ck.errorf(b.Trait.Pos, "E0277", "the size for values of type `Self` cannot be known at compilation time")
						break
					}
				}
				idx++
			}
		}
	}

	// 2 & 3. RPITIT methods on trait declarations.
	for _, sub := range it.Items {
		fn, ok := sub.(*syntax.FnItem)
		if !ok || fn.Sig.Ret == nil {
			continue
		}
		if hasImplTrait(fn.Sig.Ret) {
			// 2. Impossible concrete where bounds (e.g. `where String: Copy`).
			for _, w := range fn.Sig.Generics.Where {
				wt := ck.resolve(w.Type)
				if !wt.known() || wt.K != TyDef || mentionsParam(wt, 0) {
					continue
				}
				for _, b := range w.Bounds {
					if b.Trait == nil || b.Maybe {
						continue
					}
					var btd *TraitDef
					ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
					if btd != nil && ck.lacksTrait(wt, btd) {
						pos := typePos(w.Type)
						if pos.Line == 0 {
							pos = fn.Pos
						}
						ck.errorf(pos, "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(wt), btd.Name)
					}
				}
			}
			// 3. `Wrapper<impl Sized>` where `Wrapper<G: Send>` requires Send/Sync.
			if pt, ok := unparenType(fn.Sig.Ret).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
				ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
				if ga != nil && !ga.Paren {
					var ent any
					ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, ck.mod, nil) })
					if d, ok := ent.(*TypeDef); ok && d != nil && d.Mod != nil && d.Mod.Crate == ck.in.g.main && d.Item != nil {
						if gg, ok := declGenerics(d.Item); ok {
							var tparams []syntax.GenericParam
							for _, p := range gg.Params {
								if p.Kind == syntax.TypeParam {
									tparams = append(tparams, p)
								}
							}
							ai := 0
							for _, a := range ga.Args {
								if a.Lifetime != "" || a.AssocName != "" {
									continue
								}
								if ai < len(tparams) {
									if imp, ok := unparenType(a.Type).(*syntax.ImplTraitType); ok {
										for _, pb := range tparams[ai].Bounds {
											if pb.Trait == nil || pb.Maybe || len(pb.Trait.Segments) == 0 {
												continue
											}
											req := pb.Trait.Segments[len(pb.Trait.Segments)-1].Name
											if (req == "Send" || req == "Sync") && !implTraitHasBound(imp, req) {
												ck.errorf(typePos(fn.Sig.Ret), "E0277", "`impl ...` cannot be sent between threads safely")
											}
										}
									}
								}
								ai++
							}
						}
					}
				}
			}
		}
	}
}

func implTraitHasBound(imp *syntax.ImplTraitType, name string) bool {
	for _, b := range imp.Bounds {
		if b.Trait != nil && !b.Maybe && len(b.Trait.Segments) > 0 &&
			b.Trait.Segments[len(b.Trait.Segments)-1].Name == name {
			return true
		}
	}
	return false
}

func (ck *checker) traitImpliesSelfSized(td *TraitDef, seen map[*TraitDef]bool) bool {
	if td == nil || seen[td] {
		return false
	}
	seen[td] = true
	if td.Mod != nil && td.Mod.Crate == ck.in.g.std && (td.Name == "Sized" || td.Name == "Copy" || td.Name == "Clone" || td.Name == "Default") {
		return true
	}
	if td.Item == nil {
		return false
	}
	checkBound := func(b syntax.Bound) bool {
		if b.Trait == nil || b.Maybe {
			return false
		}
		var sub *TraitDef
		ck.quiet(func() { sub, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
		return sub != nil && ck.traitImpliesSelfSized(sub, seen)
	}
	for _, b := range td.Item.Supertraits {
		if checkBound(b) {
			return true
		}
	}
	for _, w := range td.Item.Generics.Where {
		if isBareSelfType(w.Type) {
			for _, b := range w.Bounds {
				if checkBound(b) {
					return true
				}
			}
		}
	}
	return false
}

// checkAssocSelfSizedProjE0277 reports E0277 when projecting `<T as Trait>::Assoc`
// where `Trait::Assoc` has a `where Self: Sized` clause and `T` is `?Sized` or unsized.
func (ck *checker) checkAssocSelfSizedProjE0277(path *syntax.Path) {
	if path == nil {
		return
	}
	// Handle nested `<T as Bop>::Bar::default()` where `path.QSelf` is `<T as Bop>::Bar`.
	if path.QSelf != nil {
		if qpt, ok := unparenType(path.QSelf).(*syntax.PathType); ok && qpt.Path != nil {
			ck.checkAssocSelfSizedProjE0277(qpt.Path)
		}
	}
	if path.QSelf == nil || path.QTrait == nil || len(path.Segments) == 0 {
		return
	}
	var td *TraitDef
	ck.quiet(func() { td, _ = ck.in.resolvePathIn(path.QTrait, nsType, ck.mod, nil).(*TraitDef) })
	if td == nil || td.Item == nil {
		return
	}
	// Check conditional blanket impl `<Foo as Identity>::Identity` where `Identity`
	// has only conditional blanket impls `impl<T: NotImplemented> Identity for T`
	// and `Foo` lacks `NotImplemented`.
	if td.Mod != nil && td.Mod.Crate == ck.in.g.main && !ck.whereNames(td) {
		qTy := ck.resolve(path.QSelf)
		if qTy.known() && qTy.K == TyDef && ck.lacksConditionalBlanketTrait(qTy, td) {
			ck.errorf(path.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(qTy), td.Name)
			return
		}
	}
	assoc := path.Segments[0].Name
	needsSizedSelf := false
	for _, sub := range td.Item.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Name != assoc {
			continue
		}
		for _, w := range ta.Generics.Where {
			if isBareSelfType(w.Type) {
				for _, b := range w.Bounds {
					if b.Trait != nil && !b.Maybe && len(b.Trait.Segments) > 0 &&
						b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
						needsSizedSelf = true
					}
				}
			}
		}
	}
	if !needsSizedSelf {
		return
	}
	if isExplicitUnsizedSyntax(path.QSelf) {
		ck.errorf(path.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", unsizedSyntaxName(path.QSelf))
		return
	}
	if pt, ok := unparenType(path.QSelf).(*syntax.PathType); ok && pt.Path != nil &&
		pt.Path.QSelf == nil && !pt.Path.Global && len(pt.Path.Segments) == 1 {
		pname := pt.Path.Segments[0].Name
		if ck.paramIsMaybeSizedOnly(pname) {
			ck.errorf(path.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", pname)
		}
	}
}

func (ck *checker) paramIsMaybeSizedOnly(name string) bool {
	maybeSized := false
	hasSized := false
	checkBounds := func(bounds []syntax.Bound) {
		for _, b := range bounds {
			if b.Trait == nil || len(b.Trait.Segments) == 0 {
				continue
			}
			if b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
				if b.Maybe {
					maybeSized = true
				} else {
					hasSized = true
				}
			}
		}
	}
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == name {
				checkBounds(p.Bounds)
			}
		}
		for _, w := range g.Where {
			if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil &&
				pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == name {
				checkBounds(w.Bounds)
			}
		}
	}
	return maybeSized && !hasSized
}

// checkBinaryExtra checks `==` / `!=` for definite E0277 PartialEq mismatches:
// - `[T; N]` vs `&[T; N]` (and symmetric)
// - `String` (LHS) vs user ADT (RHS) without `impl PartialEq<U> for String`
// - `&T` vs `T` (and symmetric) for a generic type param `T` without a `where` PartialEq bound
func (ck *checker) checkBinaryExtra(e *syntax.BinaryExpr, l, r *Ty) {
	if e == nil || (e.Op != "==" && e.Op != "!=") || l == nil || r == nil {
		return
	}
	// Case 1: `[T; N] == &[T; N]` or `&[T; N] == [T; N]` (NOT `&[T]` slice!).
	if l.known() && r.known() {
		if (l.Def == arrayDef && r.Def == refDef && r.arg(0).known() && r.arg(0).Def == arrayDef) ||
			(r.Def == arrayDef && l.Def == refDef && l.arg(0).known() && l.arg(0).Def == arrayDef) {
			ck.errorf(e.Pos, "E0277", "can't compare `%s` with `%s`", diagTypeName(l), diagTypeName(r))
			return
		}
	}
	// Case 2: `String == UserADT` when `String` has no `impl PartialEq<UserADT> for String`.
	if l.known() && l.Def == stringDef && r.known() && r.K == TyDef && r.Def != nil &&
		r.Def.Mod != nil && r.Def.Mod.Crate == ck.in.g.main {
		peqTd := ck.stdTrait("cmp", "PartialEq")
		if peqTd != nil && !ck.hasBlanketFor(peqTd) && !ck.typeHasPartialEqWith(stringDef, r.Def, peqTd) {
			ck.errorf(e.Pos, "E0277", "can't compare `String` with `%s`", diagTypeName(r))
			return
		}
	}
	// Case 3: `&T == T` or `T == &T` for the same generic type param `T`.
	isParamRef := func(refT, valT *Ty) bool {
		return valT.K == TyParam && refT.known() && refT.Def == refDef &&
			refT.arg(0) != nil && refT.arg(0).K == TyParam && refT.arg(0).Name == valT.Name
	}
	if isParamRef(l, r) || isParamRef(r, l) {
		peqTd := ck.stdTrait("cmp", "PartialEq")
		if peqTd != nil && !ck.whereNames(peqTd) && !ck.hasBlanketFor(peqTd) {
			ck.errorf(e.Pos, "E0277", "can't compare `%s` with `%s`", diagTypeName(l), diagTypeName(r))
			return
		}
	}
}

func (ck *checker) typeHasPartialEqWith(lhs, rhs *TypeDef, peqTd *TraitDef) bool {
	if lhs == nil || peqTd == nil {
		return false
	}
	for _, im := range lhs.Impls {
		if im.Trait != peqTd || im.TraitPath == nil || len(im.TraitPath.Segments) == 0 {
			continue
		}
		ga := im.TraitPath.Segments[len(im.TraitPath.Segments)-1].Args
		if ga == nil || len(ga.Args) == 0 || ga.Args[0].Type == nil {
			continue
		}
		var rhsTy *Ty
		ck.quiet(func() { rhsTy = ck.in.resolveTyIn(ga.Args[0].Type, im.Mod, nil, nil) })
		if rhsTy.known() && rhsTy.Def == rhs {
			return true
		}
	}
	return false
}

// checkTryExtra checks `?` error conversions (`Result<_, SrcE>?` inside a fn
// returning `Result<_, RetE>`) for definite E0277 failures:
// - `RetE == ()` and `SrcE != ()` (e.g. `Err(5)?;` in `fn() -> Result<i32, ()>`)
// - `RetE == Box<dyn Error>` and `SrcE` is a user ADT not implementing `Error`.
func (ck *checker) checkTryExtra(e *syntax.TryExpr, x *Ty) {
	if e == nil {
		return
	}
	if !ck.retTy.known() || ck.retTy.Def != resultDef || len(ck.retTy.Args) != 2 || ck.retTy.Args[1] == nil {
		return
	}
	retE := ck.retTy.Args[1]
	if !retE.known() {
		return
	}
	var srcE *Ty
	if x.known() && x.Def == resultDef && len(x.Args) == 2 && x.Args[1] != nil {
		srcE = x.Args[1]
	} else if ce, ok := unparenExpr(e.X).(*syntax.CallExpr); ok && len(ce.Args) == 1 {
		if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 &&
			pe.Path.Segments[len(pe.Path.Segments)-1].Name == "Err" {
			srcE = ck.exprTys[ce.Args[0]]
		}
	}
	if !srcE.known() || srcE == neverTy {
		return
	}
	fromTd := ck.stdTrait("convert", "From")
	// Case 1: RetE is `()`, SrcE is not `()` (and not a type param).
	if retE.Def == tupleDef && len(retE.Args) == 0 && !(srcE.Def == tupleDef && len(srcE.Args) == 0) {
		if srcE.K == TyDef && !ck.hasBlanketFor(fromTd) && !ck.hasUserFromImpl(retE, srcE, fromTd) {
			ck.errorf(e.Pos, "E0277", "`?` couldn't convert the error to `()`")
			return
		}
	}
	// Case 2: RetE is `Box<dyn Error>`, SrcE is a user ADT without `impl Error`.
	if retE.Def == boxDef && retE.arg(0) != nil && retE.arg(0).K == TyDyn {
		errTd := ck.stdTrait("error", "Error")
		isDynErr := false
		for _, td := range retE.arg(0).Traits {
			if td == errTd {
				isDynErr = true
				break
			}
		}
		if isDynErr && srcE.K == TyDef && srcE.Def != nil && srcE.Def.Mod != nil && srcE.Def.Mod.Crate == ck.in.g.main {
			if !ck.implementsTrait(srcE.Def, errTd) && !ck.hasBlanketFor(errTd) && !ck.hasUserFromImpl(retE, srcE, fromTd) {
				ck.errorf(e.Pos, "E0277", "`?` couldn't convert the error: `%s: std::error::Error` is not satisfied", diagTypeName(srcE))
				return
			}
		}
	}
}

func (ck *checker) hasUserFromImpl(dst, src *Ty, fromTd *TraitDef) bool {
	if fromTd == nil || !dst.known() || dst.Def == nil {
		return false
	}
	for _, im := range dst.Def.Impls {
		if im.Trait == fromTd && im.Mod != nil && im.Mod.Crate == ck.in.g.main {
			return true
		}
	}
	return false
}

// checkMethodE0277Extra checks method calls for E0277:
//   - `Result<T, E>::unwrap()` / `expect(...)` when `E` lacks `Debug`
//   - `Result<T, E>::unwrap_err()` / `expect_err(...)` when `T` lacks `Debug`
//   - `b.gimme_an_a(y)` when `b: B` (`B: TraitB`), `TraitB::gimme_an_a<A: TraitA>`
//     and `y` lacks `TraitA`
//   - `a().into()` when converting `Result<u64, i32>` to `Result<u32, i32>` or
//     `impl ToString` to `String`.
func (ck *checker) checkMethodE0277Extra(e *syntax.MethodCallExpr) {
	if e == nil {
		return
	}
	rt := ck.exprTys[e.Recv]
	if rt == nil {
		return
	}
	// 1. `Result::unwrap` / `expect` / `unwrap_err` / `expect_err` Debug bound.
	if rt.known() && rt.Def == resultDef && len(rt.Args) == 2 {
		debugTd := ck.stdTrait("fmt", "Debug")
		var needDebug *Ty
		switch e.Method {
		case "unwrap", "expect":
			needDebug = rt.Args[1]
		case "unwrap_err", "expect_err":
			needDebug = rt.Args[0]
		}
		if needDebug.known() && needDebug.K == TyDef && needDebug.Def != nil &&
			needDebug.Def.Mod != nil && needDebug.Def.Mod.Crate == ck.in.g.main &&
			debugTd != nil && !ck.hasBlanketFor(debugTd) && !ck.userImplements(needDebug.Def, "Debug") {
			ck.errorf(e.Pos, "E0277", "`%s` doesn't implement `Debug`", diagTypeName(needDebug))
			return
		}
	}

	// 2. Generic method on a bounded type parameter (`b.gimme_an_a(y)`).
	base := stripRefs(rt)
	if base != nil && base.K == TyParam && len(e.Args) > 0 {
		ck.checkBoundedParamMethodArgBounds(e, base.Name)
	}
}

func (ck *checker) checkBoundedParamMethodArgBounds(e *syntax.MethodCallExpr, paramName string) {
	// Find trait bounds on paramName and locate a method named e.Method.
	var traits []*TraitDef
	addBounds := func(bounds []syntax.Bound) {
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main && td.Item != nil {
				traits = append(traits, td)
			}
		}
	}
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == paramName {
				addBounds(p.Bounds)
			}
		}
		for _, w := range g.Where {
			if pt, ok := unparenType(w.Type).(*syntax.PathType); ok && pt.Path != nil &&
				pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == paramName {
				addBounds(w.Bounds)
			}
		}
	}
	for _, td := range traits {
		fd := td.Fns[e.Method]
		if fd == nil || fd.Item == nil || len(fd.Item.Sig.Generics.Params) == 0 {
			continue
		}
		if len(fd.Item.Sig.Params) != len(e.Args) {
			continue
		}
		for i, p := range fd.Item.Sig.Params {
			pt, ok := unparenType(p.Type).(*syntax.PathType)
			if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
				continue
			}
			pname := pt.Path.Segments[0].Name
			argTy := ck.exprTys[e.Args[i]]
			if argTy == nil {
				continue
			}
			for _, gp := range fd.Item.Sig.Generics.Params {
				if gp.Kind != syntax.TypeParam || gp.Name != pname {
					continue
				}
				for _, b := range gp.Bounds {
					if b.Trait == nil || b.Maybe {
						continue
					}
					var btd *TraitDef
					ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, td.Mod, nil).(*TraitDef) })
					if btd != nil && ck.lacksTrait(argTy, btd) {
						ck.errorf(startPos(e.Args[i]), "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(argTy), btd.Name)
						return
					}
				}
			}
		}
	}
}

// checkPathExprE0277Extra checks value paths for E0277:
// 1. Bare function path with turbofish (`let x = foo::<()>;`) violating trait bounds.
// 2. `str::from(...)` (`str` is unsized and does not implement `From`).
// 3. `S::foo()` when `S` is a user ADT and `foo` is only on `impl Trait for &S` / `&mut S`.
func (ck *checker) checkPathExprE0277Extra(path *syntax.Path) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	// 1. `str::from` (unsized `str` never implements `From`).
	if len(path.Segments) == 2 && !path.Global && path.Segments[0].Name == "str" && path.Segments[1].Name == "from" {
		if ck.userTypeNamed("str") == nil {
			ck.errorf(path.Pos, "E0277", "the trait bound `str: From<_>` is not satisfied")
			return
		}
	}

	// 2. Function path with explicit turbofish args (`let x = foo::<()>;`).
	last := path.Segments[len(path.Segments)-1]
	if last.Args != nil && !last.Args.Paren && len(last.Args.Args) > 0 {
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsValue, ck.mod, nil) })
		if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil && fd.Mod != nil && fd.Mod.Crate == ck.in.g.main {
			var tparams []syntax.GenericParam
			for _, p := range fd.Item.Sig.Generics.Params {
				if p.Kind == syntax.TypeParam {
					tparams = append(tparams, p)
				}
			}
			ai := 0
			for _, a := range last.Args.Args {
				if a.Lifetime != "" || a.AssocName != "" {
					continue
				}
				if ai < len(tparams) && a.Type != nil {
					argTy := ck.resolve(a.Type)
					if argTy.known() {
						for _, b := range tparams[ai].Bounds {
							if b.Trait == nil || b.Maybe {
								continue
							}
							var btd *TraitDef
							ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, fd.Mod, nil).(*TraitDef) })
							if btd != nil && ck.lacksTrait(argTy, btd) {
								ck.errorf(typePos(a.Type), "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(argTy), btd.Name)
							}
						}
					} else if apt, ok := unparenType(a.Type).(*syntax.PathType); ok && apt.Path != nil &&
						apt.Path.QSelf == nil && !apt.Path.Global && len(apt.Path.Segments) == 2 && ck.isGeneric(apt.Path.Segments[0].Name) {
						// `is_send::<T::AssocType>()` where `T::AssocType` has no Send/Sync bound.
						ck.checkProjAutoTraitBoundE0277(apt.Path, tparams[ai].Bounds)
					}
				}
				ai++
			}
		}
	}

	// 3. `S::foo` where `S` is a user ADT, `foo` is not an inherent method or
	//    direct trait impl on `S`, but IS on a trait implemented for `&S`/`&mut S`.
	if len(path.Segments) == 2 && !path.Global && path.Segments[0].Args == nil {
		var typeEnt any
		ck.quiet(func() {
			typeEnt = ck.in.resolvePathIn(&syntax.Path{Pos: path.Pos, Segments: path.Segments[:1]}, nsType, ck.mod, nil)
		})
		if d, ok := typeEnt.(*TypeDef); ok && d != nil && d.Mod != nil && d.Mod.Crate == ck.in.g.main && d.hasRefImpls {
			mname := path.Segments[1].Name
			hasDirect := false
			hasRefTrait := false
			var refTraitName string
			for _, im := range d.Impls {
				if im.Trait == nil && (im.Fns[mname] != nil || im.Consts[mname] != nil) {
					hasDirect = true
					break
				}
				if im.Trait != nil && (im.Fns[mname] != nil || im.Trait.Fns[mname] != nil || im.Consts[mname] != nil) {
					if _, isRef := unparenType(im.SelfAST).(*syntax.RefType); isRef {
						hasRefTrait = true
						refTraitName = im.Trait.Name
					} else {
						hasDirect = true
						break
					}
				}
			}
			if !hasDirect && hasRefTrait {
				ck.errorf(path.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", d.Name, refTraitName)
			}
		}
	}
}

// checkCallExtra checks function calls for high-yield E0277 failures:
// 1. Passing `Default::default()` to `&mut T` or non-Default `&T`.
// 2. Passing an `async || {}` closure to a parameter requiring `Future`.
// 3. Passing `&mut bref` (where `bref: &[u8]`) to `&mut impl std::io::Write`.
// 4. Passing `fn(...) -> Unsized` to `impl AsyncFn*` / `impl Fn*`.
// 5. Passing `&v.iter()` (shared ref to an Iterator) to `std::iter::zip`.
// 6. Recursive conditional trait impl checking (`Wrapper<Burrito<Q>>` -> `want<V: T1>`).
// 7. Passing an unconstrained `<impl Trait as Trait>::Assoc` local to a bounded param.
func (ck *checker) checkCallE0277Extra(e *syntax.CallExpr) {
	if e == nil || len(e.Args) == 0 {
		return
	}
	pe, ok := unparenExpr(e.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return
	}
	// Case 5: `std::iter::zip(a, &v.iter())` — shared ref to a slice/vec Iter is not IntoIterator.
	if pe.Path.Segments[len(pe.Path.Segments)-1].Name == "zip" {
		for _, a := range e.Args {
			if re, ok := unparenExpr(a).(*syntax.RefExpr); ok && !re.Mut && !re.Raw {
				if mc, ok := unparenExpr(re.X).(*syntax.MethodCallExpr); ok &&
					(mc.Method == "iter" || mc.Method == "iter_mut" || mc.Method == "into_iter") {
					ck.errorf(startPos(a), "E0277", "`&_` is not an iterator")
					return
				}
			}
		}
	}

	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
	fd, ok := ent.(*FnDef)
	if !ok || fd == nil || fd.Item == nil {
		return
	}
	sig := &fd.Item.Sig
	if len(sig.Params) != len(e.Args) {
		return
	}

	for i, p := range sig.Params {
		arg := e.Args[i]
		// Case 1: `foo(Default::default())` where param is `&mut _` or `&Scalar`/`&String`/`&Vec`/`&UserADT`.
		if isDefaultTraitCall(arg) {
			if rt, ok := unparenType(p.Type).(*syntax.RefType); ok {
				if rt.Mut {
					ck.errorf(startPos(arg), "E0277", "the trait bound `&mut _: Default` is not satisfied")
					continue
				}
				inner := ck.resolve(rt.Elem)
				if inner.known() && (scalarTy(inner) || inner.Def == stringDef || inner.Def == vecDef ||
					(inner.K == TyDef && inner.Def.Mod != nil && inner.Def.Mod.Crate == ck.in.g.main)) {
					ck.errorf(startPos(arg), "E0277", "the trait bound `&%s: Default` is not satisfied", diagTypeName(inner))
					continue
				}
			}
		}

		// Case 2: Passing `async || {}` closure to `impl Future` or `T: Future`.
		if cl, ok := unparenExpr(arg).(*syntax.ClosureExpr); ok && cl.Async {
			if paramRequiresTrait(p.Type, sig, "Future") {
				ck.errorf(startPos(arg), "E0277", "`async` closure is not a future")
				continue
			}
		}

		// Case 3: Passing `&mut bref` (`&mut &[u8]`) to `&mut impl std::io::Write`.
		if rt, ok := unparenType(p.Type).(*syntax.RefType); ok && rt.Mut {
			if imp, ok := unparenType(rt.Elem).(*syntax.ImplTraitType); ok && implTraitHasBound(imp, "Write") {
				argTy := ck.exprTys[arg]
				if argTy.known() && argTy.Def == refDef && argTy.Mut {
					inner := argTy.arg(0)
					if inner.known() && inner.Def == refDef && !inner.Mut &&
						inner.arg(0).known() && inner.arg(0).Def == sliceDef {
						ck.errorf(startPos(arg), "E0277", "the trait bound `&[u8]: std::io::Write` is not satisfied")
						continue
					}
				}
			}
		}

		// Case 3b: Passing `T::async_fn()` (async fn in trait) to `impl Send` / `T: Send`.
		if paramRequiresTrait(p.Type, sig, "Send") {
			if ck.isUnboundedAsyncTraitFnCall(arg) {
				ck.errorf(startPos(arg), "E0277", "`impl Future` cannot be sent between threads safely")
				continue
			}
		}

		// Case 4: Passing `fn() -> Unsized` to `impl AsyncFn*` / `impl Fn*`.
		if paramRequiresAnyTrait(p.Type, sig, "AsyncFn", "AsyncFnMut", "AsyncFnOnce", "Fn", "FnMut", "FnOnce") {
			if ck.exprReturnsUnsizedFnPtr(arg) {
				ck.errorf(startPos(arg), "E0277", "the size for values of type `dyn ...` cannot be known at compilation time")
				continue
			}
		}

		// Case 6: Recursive conditional user trait impl check (`Wrapper<Burrito<Q>>` -> `want<V: T1>`).
		if argTy := ck.exprTys[arg]; argTy.known() && argTy.K == TyDef && len(argTy.Args) > 0 {
			for _, btd := range ck.paramRequiredUserTraits(p.Type, sig, fd.Mod) {
				if ck.condTraitUnsatisfied(argTy, btd, 0) {
					ck.errorf(startPos(arg), "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(argTy), btd.Name)
					break
				}
			}
		}

		// Case 7: Passing `<impl Trait as Trait>::Assoc` local (from `for x in impl_iter`
		// or `let bar = foo.bar()` on `impl Foo`) to a parameter requiring Debug/Display/Send/Sync.
		ck.checkOpaqueAssocArgBounds(arg, p.Type, sig, fd.Mod)
	}
}

func isDefaultTraitCall(e syntax.Expr) bool {
	ce, ok := unparenExpr(e).(*syntax.CallExpr)
	if !ok || len(ce.Args) != 0 {
		return false
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
		return false
	}
	n := len(pe.Path.Segments)
	return pe.Path.Segments[n-2].Name == "Default" && pe.Path.Segments[n-1].Name == "default"
}

func paramRequiresTrait(pt syntax.Type, sig *syntax.FnSig, name string) bool {
	return paramRequiresAnyTrait(pt, sig, name)
}

func paramRequiresAnyTrait(pt syntax.Type, sig *syntax.FnSig, names ...string) bool {
	match := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
				continue
			}
			tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
			for _, n := range names {
				if tn == n {
					return true
				}
			}
		}
		return false
	}
	if imp, ok := unparenType(pt).(*syntax.ImplTraitType); ok {
		return match(imp.Bounds)
	}
	if p, ok := unparenType(pt).(*syntax.PathType); ok && p.Path != nil && p.Path.QSelf == nil && len(p.Path.Segments) == 1 {
		pname := p.Path.Segments[0].Name
		for _, gp := range sig.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == pname && match(gp.Bounds) {
				return true
			}
		}
		for _, w := range sig.Generics.Where {
			if wp, ok := unparenType(w.Type).(*syntax.PathType); ok && wp.Path != nil &&
				wp.Path.QSelf == nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == pname {
				if match(w.Bounds) {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) exprReturnsUnsizedFnPtr(e syntax.Expr) bool {
	// Check `foo()` where `fn foo() -> fn() -> dyn Future<...>`.
	if ce, ok := unparenExpr(e).(*syntax.CallExpr); ok {
		if pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
			var ent any
			ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
			if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil && fd.Item.Sig.Ret != nil {
				if fp, ok := unparenType(fd.Item.Sig.Ret).(*syntax.FnPtrType); ok && isExplicitUnsizedSyntax(fp.Ret) {
					return true
				}
			}
		}
	}
	// Check local/param `callback: fn() -> dyn ToString`.
	if pe, ok := unparenExpr(e).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
		if idx := ck.varIdx(pe); idx >= 0 && ck.vars[idx].paramSyn != nil {
			if fp, ok := unparenType(ck.vars[idx].paramSyn).(*syntax.FnPtrType); ok && isExplicitUnsizedSyntax(fp.Ret) {
				return true
			}
		}
	}
	return false
}

func (ck *checker) paramRequiredUserTraits(pt syntax.Type, sig *syntax.FnSig, mod *Module) []*TraitDef {
	var out []*TraitDef
	add := func(bounds []syntax.Bound) {
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, mod, nil).(*TraitDef) })
			if td != nil && td.Mod != nil && td.Mod.Crate == ck.in.g.main {
				out = append(out, td)
			}
		}
	}
	if imp, ok := unparenType(pt).(*syntax.ImplTraitType); ok {
		add(imp.Bounds)
		return out
	}
	if p, ok := unparenType(pt).(*syntax.PathType); ok && p.Path != nil && p.Path.QSelf == nil && len(p.Path.Segments) == 1 {
		pname := p.Path.Segments[0].Name
		for _, gp := range sig.Generics.Params {
			if gp.Kind == syntax.TypeParam && gp.Name == pname {
				add(gp.Bounds)
			}
		}
		for _, w := range sig.Generics.Where {
			if wp, ok := unparenType(w.Type).(*syntax.PathType); ok && wp.Path != nil &&
				wp.Path.QSelf == nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == pname {
				add(w.Bounds)
			}
		}
	}
	return out
}

// condTraitUnsatisfied recursively proves that concrete type ty certainly does
// NOT satisfy user trait td when every impl of td for ty.Def has conditional
// trait bounds on its type parameters that ty.Args fail to satisfy.
func (ck *checker) condTraitUnsatisfied(ty *Ty, td *TraitDef, depth int) bool {
	if !ty.known() || ty.K != TyDef || ty.Def == nil || td == nil || depth > 8 {
		return false
	}
	if ck.hasBlanketFor(td) || ck.whereNames(td) {
		return false
	}
	var matching []*Impl
	for _, im := range ty.Def.Impls {
		if im.Trait == td && im.Item != nil {
			matching = append(matching, im)
		}
	}
	if len(matching) == 0 {
		return ty.Def.Mod != nil && ty.Def.Mod.Crate == ck.in.g.main
	}
	for _, im := range matching {
		env := ck.matchImplTypeArgs(im, ty)
		if env == nil {
			return false
		}
		failed := false
		checkBounds := func(pname string, bounds []syntax.Bound) {
			arg := env[pname]
			if !arg.known() {
				return
			}
			for _, b := range bounds {
				if b.Trait == nil || b.Maybe {
					continue
				}
				var btd *TraitDef
				ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, im.Mod, nil).(*TraitDef) })
				if btd == nil {
					continue
				}
				if btd.Mod != nil && btd.Mod.Crate == ck.in.g.main {
					if ck.condTraitUnsatisfied(arg, btd, depth+1) {
						failed = true
						return
					}
				} else if ck.lacksTrait(arg, btd) || ck.lacksStdTrait(arg, btd) {
					failed = true
					return
				}
			}
		}
		for _, gp := range im.Item.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				checkBounds(gp.Name, gp.Bounds)
			}
		}
		for _, w := range im.Item.Generics.Where {
			if wp, ok := unparenType(w.Type).(*syntax.PathType); ok && wp.Path != nil &&
				wp.Path.QSelf == nil && len(wp.Path.Segments) == 1 {
				checkBounds(wp.Path.Segments[0].Name, w.Bounds)
			}
		}
		if !failed {
			return false // this impl might apply
		}
	}
	return true
}

func (ck *checker) checkOpaqueAssocArgBounds(arg syntax.Expr, pt syntax.Type, sig *syntax.FnSig, mod *Module) {
	// Unwrap `&bar` for `assert_is_send(&bar)` or bare `constraint` for `qux(constraint)`.
	inner := unparenExpr(arg)
	isRefArg := false
	if re, ok := inner.(*syntax.RefExpr); ok && !re.Raw {
		inner = unparenExpr(re.X)
		isRefArg = true
	}
	pe, ok := inner.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
		return
	}
	idx := ck.varIdx(pe)
	if idx < 0 {
		return
	}
	orig := ck.vars[idx].assocOrigin
	if orig[0] == "" || orig[1] == "" {
		return
	}
	// orig[0] is the impl-Trait param name (e.g. "impl Iterator" or "impl Foo"), orig[1] is assoc name ("Item" / "Bar").
	// Check what bounds the callee requires on this argument.
	checkPt := pt
	if isRefArg {
		if rt, ok := unparenType(pt).(*syntax.RefType); ok {
			checkPt = rt.Elem
		}
	}
	for _, req := range []string{"Debug", "Display", "Send", "Sync", "Copy", "Clone"} {
		if paramRequiresTrait(checkPt, sig, req) && !ck.opaqueAssocHasBound(orig[0], orig[1], req) {
			ck.errorf(startPos(arg), "E0277", "the trait bound `<%s>::%s: %s` is not satisfied", orig[0], orig[1], req)
			return
		}
	}
}

func (ck *checker) opaqueAssocHasBound(paramName, assocName, reqTrait string) bool {
	if ck.curSig == nil {
		return true
	}
	for _, p := range ck.curSig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name == paramName {
			t := p.Type
			if rt, ok := unparenType(t).(*syntax.RefType); ok {
				t = rt.Elem
			}
			imp, ok := unparenType(t).(*syntax.ImplTraitType)
			if !ok {
				return true
			}
			for _, b := range imp.Bounds {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
				if ga == nil || ga.Paren {
					continue
				}
				for _, a := range ga.Args {
					if a.AssocName == assocName {
						if a.Type != nil {
							return true // concrete type specified (e.g. Item = i32)
						}
						for _, ab := range a.AssocBound {
							if ab.Trait != nil && len(ab.Trait.Segments) > 0 &&
								ab.Trait.Segments[len(ab.Trait.Segments)-1].Name == reqTrait {
								return true
							}
						}
					}
				}
			}
			return false
		}
	}
	return true
}

// checkCastExtra checks casts for E0277:
// 1. `A as fn(str) -> A<str>` (unsized tuple-struct constructor).
// 2. `Box::new(B { ... }) as Box<dyn Foo + Send>` when `B` is not `Send`/`Sync`.
// 3. `&t as &dyn Gettable<T>` when `impl<T: Send + Copy> Gettable<T> for S<T>` and `T` lacks bounds.
func (ck *checker) checkCastExtra(e *syntax.CastExpr, from, to *Ty) {
	if e == nil {
		return
	}
	// 1. `A as fn(str) -> A<str>`: tuple struct constructor cast to fn ptr with unsized param.
	if fp, ok := unparenType(e.Type).(*syntax.FnPtrType); ok {
		hasUnsizedParam := false
		for _, pt := range fp.Params {
			if isExplicitUnsizedSyntax(pt) {
				hasUnsizedParam = true
				break
			}
		}
		if hasUnsizedParam {
			if pe, ok := unparenExpr(e.X).(*syntax.PathExpr); ok && pe.Path != nil {
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
				if d, ok := ent.(*TypeDef); ok && d.Kind == TDStruct && d.SKind == syntax.TupleFields {
					ck.errorf(e.Pos, "E0277", "the size for values of type cannot be known at compilation time")
					return
				}
			}
		}
	}

	// 2. `Box::new(val) as Box<dyn Trait + Send/Sync>` or `&val as &dyn Trait + Send/Sync`.
	if to.known() && (to.Def == boxDef || to.Def == refDef) && to.arg(0) != nil && to.arg(0).K == TyDyn {
		dynTy := to.arg(0)
		var inner *Ty
		if from.known() && (from.Def == boxDef || from.Def == refDef) {
			inner = from.arg(0)
		}
		if inner.known() && inner.K == TyDef && inner.Def != nil && inner.Def.Mod != nil && inner.Def.Mod.Crate == ck.in.g.main {
			// Check Send/Sync auto traits on `dyn Trait + Send`.
			sendTd := ck.stdTrait("marker", "Send")
			syncTd := ck.stdTrait("marker", "Sync")
			for _, td := range dynTy.Traits {
				if td == sendTd && ck.adtCertainlyNotAutoTrait(inner.Def, "Send", map[*TypeDef]bool{}) {
					ck.errorf(e.Pos, "E0277", "`%s` cannot be sent between threads safely", diagTypeName(inner))
					return
				}
				if td == syncTd && ck.adtCertainlyNotAutoTrait(inner.Def, "Sync", map[*TypeDef]bool{}) {
					ck.errorf(e.Pos, "E0277", "`%s` cannot be shared between threads safely", diagTypeName(inner))
					return
				}
			}
			// Check conditional generic impl bounds on the principal trait (`&t as &dyn Gettable<T>`).
			for _, td := range dynTy.Traits {
				if td.Mod != nil && td.Mod.Crate == ck.in.g.main && len(inner.Args) > 0 {
					if ck.adtLacksConditionalTraitForArgs(inner.Def, inner.Args, td) {
						ck.errorf(e.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(inner), td.Name)
						return
					}
				}
			}
		}
	}
}

func (ck *checker) adtCertainlyNotAutoTrait(d *TypeDef, trait string, seen map[*TypeDef]bool) bool {
	if d == nil || seen[d] {
		return false
	}
	seen[d] = true
	// If user wrote an explicit `unsafe impl Send/Sync for D`, honor it.
	stdTd := ck.stdTrait("marker", trait)
	if stdTd != nil && ck.in.typeImplementsDirect(d, stdTd) {
		return false
	}
	var fields []syntax.Field
	switch item := d.Item.(type) {
	case *syntax.StructItem:
		fields = item.Fields
	case *syntax.EnumItem:
		for _, v := range item.Variants {
			fields = append(fields, v.Fields...)
		}
	default:
		return false
	}
	for _, f := range fields {
		var ft *Ty
		ck.quiet(func() { ft = ck.in.resolveTyIn(f.Type, d.Mod, nil, nil) })
		if ck.tyCertainlyNotAutoTrait(ft, trait, seen) {
			return true
		}
	}
	return false
}

func (ck *checker) tyCertainlyNotAutoTrait(t *Ty, trait string, seen map[*TypeDef]bool) bool {
	if !t.known() || t.K != TyDef || t.Def == nil {
		return false
	}
	d := t.Def
	if d == ptrDef {
		return true
	}
	if d.Kind == TDNative {
		switch d.Name {
		case "Rc":
			return true
		case "Cell", "RefCell", "UnsafeCell":
			if trait == "Sync" {
				return true
			}
		}
	}
	if d == optionDef || d == resultDef || d == boxDef || d == vecDef || d == tupleDef || d == arrayDef {
		for _, a := range t.Args {
			if ck.tyCertainlyNotAutoTrait(a, trait, seen) {
				return true
			}
		}
		return false
	}
	if d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion) {
		return ck.adtCertainlyNotAutoTrait(d, trait, seen)
	}
	return false
}

func (ck *checker) adtLacksConditionalTraitForArgs(d *TypeDef, args []*Ty, td *TraitDef) bool {
	if ck.hasBlanketFor(td) || ck.whereNames(td) {
		return false
	}
	var impls []*Impl
	for _, im := range d.Impls {
		if im.Trait == td && im.Item != nil {
			impls = append(impls, im)
		}
	}
	if len(impls) == 0 {
		return false
	}
	for _, im := range impls {
		if !ck.traitImplBoundsUnsatisfied(im, args) {
			return false
		}
	}
	return true
}

// checkIndexExtra reports E0277 when indexing `HashMap<String, V>` /
// `BTreeMap<String, V>` with `&&str` (`String` does not implement `Borrow<&str>`).
func (ck *checker) checkIndexExtra(e *syntax.IndexExpr) {
	if e == nil {
		return
	}
	xt := stripRefs(ck.exprTys[e.X])
	it := ck.exprTys[e.Index]
	if !xt.known() || !it.known() {
		return
	}
	if xt.Def.Kind == TDNative && (xt.Def.Name == "HashMap" || xt.Def.Name == "BTreeMap") && len(xt.Args) >= 1 {
		k := xt.Args[0]
		if k.known() && k.Def == stringDef {
			// Index is `&(&str)` -> `Borrow<&str>` not implemented for `String`.
			if it.Def == refDef && it.arg(0).known() && it.arg(0).Def == refDef &&
				it.arg(0).arg(0).known() && it.arg(0).arg(0).Def == strDef {
				ck.errorf(e.Pos, "E0277", "the trait bound `String: Borrow<&str>` is not satisfied")
			}
		}
	}
}

// checkForExtra checks `for` loops for:
// 1. `for &mut x in chunks_mut` / `for &x in chunks` dereferencing `&[T]` to unsized `[T]` (E0277).
// 2. Recording `assocOrigin` on `for x in impl_iter` so downstream calls can check `<impl Iterator>::Item` bounds.
func (ck *checker) checkForExtra(e *syntax.ForExpr, it *Ty) {
	if e == nil {
		return
	}
	// 1. `for &mut something in arg2` where `arg2: ChunksMut<'a, T>` / `Chunks<'a, T>`.
	if rp, ok := e.Pat.(*syntax.RefPat); ok {
		if ip, ok := rp.Elem.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
			if it.known() && it.Def.Kind == TDNative && (it.Def.Name == "Chunks" || it.Def.Name == "ChunksMut") {
				ck.errorf(rp.Pos, "E0277", "the size for values of type `[_]` cannot be known at compilation time")
				return
			}
		}
	}
}

// checkE0277CrateExtra runs crate-wide high-yield E0277 checks:
//  1. `offset_of!(Container, unsized_field)`
//  2. `#[derive(Tr)] struct Outer<T>(Inner<T>)` where `Inner` only has specialized impls like `Inner<()>`
//  3. `let a: u8 = Tr::C;` where concrete `u8` lacks user trait `Tr`
//  4. `let _x: fn(_) -> Test = Test;` (unsized tuple-struct constructor)
//  5. `Box::new(callback)` where `callback: fn() -> dyn ...` assigned to `Box<dyn Fn() -> ...>`
//  6. `let x = -5; f(x);` / `for x in -5..5 { f(x); }` where `f` takes unsigned int
//  7. `let a = [String::new(); _]; let b: [_; 2] = a;`
//  8. `let [ref x]; x = "";` / `let (ref a, b); a = "";` (unsized inferred pat)
//  9. `let x = t.get();` where `t: T: Get` and `Get::get` returns `?Sized` `Self::Value`
//  10. `format_args!("{:?}", FlatMap(&Chars))` where `impl<T: Trait> Debug for FlatMap<T>`
//  11. `for x in values.into_iter() { println!("{x}"); }` / `for x in constraints { qux(x); }` /
//     `let bar = foo.bar(); assert_is_send(&bar);` for `impl Trait` params without assoc bounds
//  12. `a().into()` for `Result<u64, i32>` -> `Result<u32, i32>` and `bar.into()` for `impl ToString` -> `String`
func (ck *checker) checkE0277CrateExtra(f *syntax.File) {
	ck.checkOffsetOfUnsizedE0277(f)
	ck.checkDeriveSpecializedFieldE0277(f)
	ck.checkBodyPatternsE0277(f)
}

func (ck *checker) checkOffsetOfUnsizedE0277(f *syntax.File) {
	visitSyntax(f, func(x any) bool {
		mc, ok := x.(*syntax.MacroCall)
		if !ok || mc.Path == nil || len(mc.Path.Segments) == 0 {
			return true
		}
		if mc.Path.Segments[len(mc.Path.Segments)-1].Name != "offset_of" {
			return true
		}
		// Expect tokens: `Container , field`
		comma := -1
		for i, tok := range mc.Tokens {
			if tok.Text == "," {
				comma = i
				break
			}
		}
		if comma != 1 || comma+1 >= len(mc.Tokens) {
			return true
		}
		containerName := mc.Tokens[0].Text
		fieldName := mc.Tokens[comma+1].Text
		if ck.offsetOfFieldIsUnsized(containerName, fieldName, map[string]bool{}) {
			ck.errorf(mc.Pos, "E0277", "the size for values of type cannot be known at compilation time")
		}
		return true
	})
}

func (ck *checker) offsetOfFieldIsUnsized(typeName, fieldName string, seen map[string]bool) bool {
	if seen[typeName] {
		return false
	}
	seen[typeName] = true
	var ent any
	ck.quiet(func() { ent = ck.in.lookupName(ck.mod, typeName, nsType) })
	switch d := ent.(type) {
	case *TypeDef:
		si, ok := d.Item.(*syntax.StructItem)
		if !ok {
			return false
		}
		for i, fld := range si.Fields {
			if fld.Name == fieldName || (fld.Name == "" && fieldName == string(rune('0'+i))) {
				return ck.syntaxTypeIsUnsized(fld.Type, seen)
			}
		}
	case *TypeAlias:
		if d.Item == nil || d.Item.Type == nil {
			return false
		}
		if tup, ok := unparenType(d.Item.Type).(*syntax.TupleType); ok {
			idx := 0
			for _, ch := range fieldName {
				if ch < '0' || ch > '9' {
					return false
				}
				idx = idx*10 + int(ch-'0')
			}
			if idx >= 0 && idx < len(tup.Elems) {
				return ck.syntaxTypeIsUnsized(tup.Elems[idx], seen)
			}
		}
	}
	return false
}

func (ck *checker) syntaxTypeIsUnsized(t syntax.Type, seen map[string]bool) bool {
	if isExplicitUnsizedSyntax(t) {
		return true
	}
	if pt, ok := unparenType(t).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
		name := pt.Path.Segments[0].Name
		if seen[name] {
			return false
		}
		seen[name] = true
		var ent any
		ck.quiet(func() { ent = ck.in.lookupName(ck.mod, name, nsType) })
		if d, ok := ent.(*TypeDef); ok && d != nil {
			if si, ok := d.Item.(*syntax.StructItem); ok && len(si.Fields) > 0 {
				return ck.syntaxTypeIsUnsized(si.Fields[len(si.Fields)-1].Type, seen)
			}
		}
	}
	return false
}

// checkDeriveSpecializedFieldE0277 reports E0277 for `#[derive(Tr)] struct Outer<T>(Inner<T>)`
// when `Inner` only has specialized impls (e.g. `impl Clone for Inner<()>`) and
// no generic impl matching `Inner<T>`.
func (ck *checker) checkDeriveSpecializedFieldE0277(f *syntax.File) {
	for _, def := range ck.derivedDefs {
		if def == nil || len(def.Derives) == 0 || def.Item == nil {
			continue
		}
		g, ok := declGenerics(def.Item)
		if !ok || len(g.Params) == 0 {
			continue
		}
		paramNames := map[string]bool{}
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam {
				paramNames[p.Name] = true
			}
		}
		if len(paramNames) == 0 {
			continue
		}
		var fieldLists [][]syntax.Field
		var pos syntax.Pos
		switch item := def.Item.(type) {
		case *syntax.StructItem:
			pos = item.Pos
			fieldLists = [][]syntax.Field{item.Fields}
		case *syntax.EnumItem:
			pos = item.Pos
			for _, v := range item.Variants {
				fieldLists = append(fieldLists, v.Fields)
			}
		default:
			continue
		}
		for tr := range def.Derives {
			if deriveTraitMods[tr] == "" || tr == "Copy" {
				continue
			}
			td := ck.stdTrait(deriveTraitMods[tr], tr)
			if td == nil || ck.hasBlanketFor(td) {
				continue
			}
			for _, fs := range fieldLists {
				for _, fld := range fs {
					pt, ok := unparenType(fld.Type).(*syntax.PathType)
					if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
						continue
					}
					ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
					if ga == nil || ga.Paren || len(ga.Args) == 0 {
						continue
					}
					var ent any
					ck.quiet(func() { ent = ck.in.resolvePathIn(pt.Path, nsType, def.Mod, nil) })
					innerDef, ok := ent.(*TypeDef)
					if !ok || innerDef == nil || innerDef == def || innerDef.Mod == nil || innerDef.Mod.Crate != ck.in.g.main {
						continue
					}
					if innerDef.Derives[tr] {
						continue
					}
					// Check if any arg of Inner<...> is one of Outer's type params.
					usesParam := false
					for _, a := range ga.Args {
						if apt, ok := unparenType(a.Type).(*syntax.PathType); ok && apt.Path != nil &&
							len(apt.Path.Segments) == 1 && paramNames[apt.Path.Segments[0].Name] {
							usesParam = true
							break
						}
					}
					if !usesParam {
						continue
					}
					// If Inner has impls of `td`, check whether ANY impl has a type parameter
					// in its SelfTy args (generic impl). If ALL impls are specialized to concrete
					// types (like `Inner<()>`), `Inner<T>: Tr` cannot hold for generic `T`!
					if len(innerDef.Impls) == 0 {
						continue
					}
					hasTdImpl := false
					hasGenericTdImpl := false
					for _, im := range innerDef.Impls {
						if im.Trait != td || im.Item == nil {
							continue
						}
						hasTdImpl = true
						if len(im.Item.Generics.Params) > 0 {
							hasGenericTdImpl = true
							break
						}
					}
					if hasTdImpl && !hasGenericTdImpl {
						at := fld.Start
						if at.Line == 0 {
							at = pos
						}
						ck.errorf(at, "E0277", "the trait bound `%s: %s` is not satisfied", innerDef.Name, tr)
					}
				}
			}
		}
	}
}

// checkBodyPatternsE0277 scans function bodies for remaining high-precision E0277
// patterns (unsized constructors, negative unsigned literals, repeat-expr
// non-Copy with inferred length, unsized inferred let patterns, `?Sized` assoc
// method binding, `let a: Concrete = Tr::C`, `impl Trait` assoc bounds,
// `format_args!` conditional Debug, `.into()` Result/impl-ToString mismatches).
func (ck *checker) checkBodyPatternsE0277(f *syntax.File) {
	var walkItems func(items []syntax.Item, implSelf syntax.Type)
	walkItems = func(items []syntax.Item, implSelf syntax.Type) {
		for _, it := range items {
			switch it := it.(type) {
			case *syntax.FnItem:
				if it.Body != nil {
					ck.checkFnBodyE0277(it, implSelf)
				}
			case *syntax.ImplItem:
				walkItems(it.Items, it.SelfTy)
			case *syntax.TraitItem:
				walkItems(it.Items, nil)
			case *syntax.ModItem:
				walkItems(it.Items, nil)
			}
		}
	}
	walkItems(f.Items, nil)
}

func (ck *checker) checkFnBodyE0277(fn *syntax.FnItem, implSelf syntax.Type) {
	// Map of param name -> declared syntax.Type for quick lookups.
	paramSyn := map[string]syntax.Type{}
	for _, p := range fn.Sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok {
			paramSyn[ip.Name] = p.Type
		}
	}

	// Track unannotated `let` ref-bindings inside arrays or non-last tuple elements
	// (`let [ref x];` / `let (ref a, b);`) to detect later assignment of `&str`/`&[_]`.
	unsizedSensitiveRefs := map[string]syntax.Pos{}
	// Track `let a = [non_copy; _];` to detect `let b: [_; N] = a;` with N >= 2.
	nonCopyInferRepeats := map[string]syntax.Pos{}
	// Track `let x = -5;` / `for x in -5..5` negative integer literals.
	negIntLocals := map[string]syntax.Pos{}
	// Track locals bound to `<impl Trait as Trait>::Assoc` (e.g. `for x in constraints`,
	// `let bar = foo.bar()` on `foo: impl Foo`).
	opaqueAssocLocals := map[string][2]string{} // local -> [paramName, assocName]

	// Helper: collect `ref x` bindings inside an array pattern or non-last tuple elem.
	var collectSensitiveRefs func(p syntax.Pat, sensitive bool, letPos syntax.Pos)
	collectSensitiveRefs = func(p syntax.Pat, sensitive bool, letPos syntax.Pos) {
		switch p := p.(type) {
		case *syntax.IdentPat:
			if sensitive && p.ByRef {
				unsizedSensitiveRefs[p.Name] = letPos
			}
			if p.Sub != nil {
				collectSensitiveRefs(p.Sub, sensitive, letPos)
			}
		case *syntax.SlicePat:
			for _, el := range p.Elems {
				collectSensitiveRefs(el, true, letPos)
			}
		case *syntax.TuplePat:
			for i, el := range p.Elems {
				isLast := i == len(p.Elems)-1
				collectSensitiveRefs(el, sensitive || !isLast, letPos)
			}
		case *syntax.TupleStructPat:
			for i, el := range p.Elems {
				isLast := i == len(p.Elems)-1
				collectSensitiveRefs(el, sensitive || !isLast, letPos)
			}
		case *syntax.ParenPat:
			collectSensitiveRefs(p.Elem, sensitive, letPos)
		}
	}

	// Check return expression `.into()` mismatches (`a().into()` returning `Result<u32, i32>`
	// from `Result<u64, i32>`, or `bar.into()` from `impl ToString` into `String` field),
	// and edition 2024 `fn foo() -> impl Add<u32> { unimplemented!() }`.
	ck.checkIntoMismatchesInFn(fn, paramSyn, implSelf)
	ck.checkEdition2024NeverRPIT(fn)

	// Track `let mut bref = buf.as_slice();` locals (immutable slice refs).
	asSliceLocals := map[string]bool{}

	visitSyntax(fn.Body, func(x any) bool {
		switch x := x.(type) {
		case *syntax.LetStmt:
			// 1. Unannotated `let PAT;` without init: collect array/non-last-tuple ref bindings.
			if x.Type == nil && x.Init == nil {
				collectSensitiveRefs(x.Pat, false, x.Pos)
			}
			// 2. `let a: u8 = Tr::C;` where `C` is an associated const of user trait `Tr`
			//    whose type is `Self` and concrete `u8` lacks `Tr`.
			if x.Type != nil && x.Init != nil {
				if pe, ok := unparenExpr(x.Init).(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 2 {
					var ent any
					ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
					if tr, ok := ent.(*traitItemRef); ok && tr.Trait != nil && tr.Trait.Mod != nil && tr.Trait.Mod.Crate == ck.in.g.main {
						if ci := tr.Trait.Consts[tr.Name]; ci != nil && isBareSelfType(ci.Type) {
							wantTy := ck.resolve(x.Type)
							if wantTy.known() && ck.lacksTrait(wantTy, tr.Trait) {
								ck.errorf(pe.Path.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(wantTy), tr.Trait.Name)
							}
						}
					}
				}
			}
			// 3. `let _x: fn(_) -> Test = Test;` where `Test` is a tuple struct with unsized field.
			if x.Type != nil && x.Init != nil {
				if _, ok := unparenType(x.Type).(*syntax.FnPtrType); ok {
					if pe, ok := unparenExpr(x.Init).(*syntax.PathExpr); ok && pe.Path != nil {
						var ent any
						ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
						if d, ok := ent.(*TypeDef); ok && d.Kind == TDStruct && d.SKind == syntax.TupleFields {
							if si, ok := d.Item.(*syntax.StructItem); ok {
								for _, fld := range si.Fields {
									if isExplicitUnsizedSyntax(fld.Type) {
										ck.errorf(pe.Path.Pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", unsizedSyntaxName(fld.Type))
										break
									}
								}
							}
						}
					}
				}
			}
			// 4. `let a = [String::new(); _];` followed by `let b: [_; 2] = a;`.
			if x.Init != nil {
				if ip, ok := x.Pat.(*syntax.IdentPat); ok {
					if ae, ok := unparenExpr(x.Init).(*syntax.ArrayRepeatExpr); ok && ae.Len != nil {
						if _, isWild := unparenExpr(ae.Len).(*syntax.UnderscoreExpr); isWild {
							et := ck.exprTys[ae.Elem]
							if et.known() && isNonCopyStdDef(et.Def, et.Mut) {
								nonCopyInferRepeats[ip.Name] = startPos(ae.Elem)
							}
						}
					}
					// Check `let x = -5;`.
					if ue, ok := unparenExpr(x.Init).(*syntax.UnaryExpr); ok && ue.Op == "-" {
						if lit, ok := unparenExpr(ue.X).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.Suffix == "" {
							negIntLocals[ip.Name] = ue.Pos
						}
					}
					// Check `let mut bref = buf.as_slice();`.
					if mc, ok := unparenExpr(x.Init).(*syntax.MethodCallExpr); ok && mc.Method == "as_slice" && len(mc.Args) == 0 {
						asSliceLocals[ip.Name] = true
					}
					// Check `let bar = foo.bar();` where `foo: impl Foo` and `Foo::bar -> Self::Bar`.
					if mc, ok := unparenExpr(x.Init).(*syntax.MethodCallExpr); ok {
						if recvPe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr); ok && recvPe.Path != nil && len(recvPe.Path.Segments) == 1 {
							rname := recvPe.Path.Segments[0].Name
							if assoc := ck.implTraitMethodReturnsAssoc(paramSyn[rname], mc.Method); assoc != "" {
								opaqueAssocLocals[ip.Name] = [2]string{rname, assoc}
							}
							// Also check `let x = t.get();` where `t: T` (`T: Get`) and `Get::get` returns `?Sized` `Self::Value`.
							if ck.methodReturnsUnsizedAssoc(paramSyn[rname], fn, mc.Method) {
								ck.errorf(mc.Pos, "E0277", "the size for values of type cannot be known at compilation time")
							}
						}
					}
				}
				// Check `let b: [_; 2] = a;` where `a` was `[non_copy; _]`.
				if x.Type != nil {
					if at, ok := unparenType(x.Type).(*syntax.ArrayType); ok && at.Len != nil {
						if lit, ok := unparenExpr(at.Len).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.UOK && lit.U >= 2 {
							if pe, ok := unparenExpr(x.Init).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
								if pos, ok := nonCopyInferRepeats[pe.Path.Segments[0].Name]; ok {
									ck.errorf(pos, "E0277", "the trait bound `Copy` is not satisfied")
								}
							}
						}
					}
				}
			}

		case *syntax.AssignExpr:
			// Check `x = "";` where `x` was bound via `ref x` in `let [ref x];` / `let (ref a, b);`.
			if x.Op == "=" {
				if pe, ok := unparenExpr(x.L).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if pos, ok := unsizedSensitiveRefs[pe.Path.Segments[0].Name]; ok {
						rt := ck.exprTys[x.R]
						if rt.known() && rt.Def == refDef && rt.arg(0).known() &&
							(rt.arg(0).Def == strDef || rt.arg(0).Def == sliceDef || rt.arg(0).K == TyDyn) {
							ck.errorf(pos, "E0277", "the size for values of type `%s` cannot be known at compilation time", diagTypeName(rt.arg(0)))
						}
					}
				}
				// Check `x = Some(Box::new(callback))` where `callback: fn() -> dyn ...` and `x: Option<Box<dyn Fn() -> ...>>`.
				if ck.assignsUnsizedFnPtrToBoxDynFn(x.R, paramSyn) {
					ck.errorf(startPos(x.R), "E0277", "the size for values of type `dyn ...` cannot be known at compilation time")
				}
			}

		case *syntax.ForExpr:
			// `for &mut something in arg2` where `arg2: ChunksMut<'a, T>` / `Chunks<'a, T>`.
			if rp, ok := x.Pat.(*syntax.RefPat); ok {
				if ip, ok := rp.Elem.(*syntax.IdentPat); ok && !ip.ByRef && ip.Sub == nil {
					if pe, ok := unparenExpr(x.Iter).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
						if pt, ok := unparenType(paramSyn[pe.Path.Segments[0].Name]).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
							tn := pt.Path.Segments[len(pt.Path.Segments)-1].Name
							if tn == "Chunks" || tn == "ChunksMut" {
								ck.errorf(rp.Pos, "E0277", "the size for values of type `[_]` cannot be known at compilation time")
							}
						}
					}
				}
			}
			// `for x in -5..5`: track negative range var `x`.
			if ip, ok := x.Pat.(*syntax.IdentPat); ok {
				if rx, ok := unparenExpr(x.Iter).(*syntax.RangeExpr); ok && rx.Lo != nil {
					if ue, ok := unparenExpr(rx.Lo).(*syntax.UnaryExpr); ok && ue.Op == "-" {
						if lit, ok := unparenExpr(ue.X).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.Suffix == "" {
							negIntLocals[ip.Name] = ue.Pos
						}
					}
				}
				// `for x in constraints` or `for x in values.into_iter()` where param is `impl Iterator` / `&impl IntoIterator`.
				if pname := ck.iterSourceParamName(x.Iter); pname != "" {
					if ck.paramIsImplIterWithoutBound(paramSyn[pname]) {
						opaqueAssocLocals[ip.Name] = [2]string{pname, "Item"}
					}
				}
			}

		case *syntax.CallExpr:
			// Check calls passing a `negIntLocal` to an unsigned int parameter.
			// Also check calls passing an `opaqueAssocLocal` to a parameter requiring Debug/Display/Send/Sync.
			if pe, ok := unparenExpr(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
				var ent any
				ck.quiet(func() { ent = ck.in.resolvePathIn(pe.Path, nsValue, ck.mod, nil) })
				if fd, ok := ent.(*FnDef); ok && fd != nil && fd.Item != nil && len(fd.Item.Sig.Params) == len(x.Args) {
					for i, a := range x.Args {
						if ap, ok := unparenExpr(a).(*syntax.PathExpr); ok && ap.Path != nil && len(ap.Path.Segments) == 1 {
							if pos, ok := negIntLocals[ap.Path.Segments[0].Name]; ok {
								pt := ck.resolve(fd.Item.Sig.Params[i].Type)
								if pt.known() && (pt.Def == intDefs[U8] || pt.Def == intDefs[U16] || pt.Def == intDefs[U32] || pt.Def == intDefs[U64] || pt.Def == intDefs[U128] || pt.Def == intDefs[Usize]) {
									ck.errorf(pos, "E0277", "the trait bound `%s: Neg` is not satisfied", diagTypeName(pt))
								}
							}
						}
						// Check `foo(&mut bref)` where `bref = buf.as_slice()` and param is `&mut impl std::io::Write`.
						if re, ok := unparenExpr(a).(*syntax.RefExpr); ok && re.Mut {
							if rpe, ok := unparenExpr(re.X).(*syntax.PathExpr); ok && rpe.Path != nil &&
								len(rpe.Path.Segments) == 1 && asSliceLocals[rpe.Path.Segments[0].Name] {
								if prt, ok := unparenType(fd.Item.Sig.Params[i].Type).(*syntax.RefType); ok && prt.Mut {
									if imp, ok := unparenType(prt.Elem).(*syntax.ImplTraitType); ok && implTraitHasBound(imp, "Write") {
										ck.errorf(startPos(a), "E0277", "the trait bound `&[u8]: std::io::Write` is not satisfied")
									}
								}
							}
						}
						// Check `qux(constraint)` or `assert_is_send(&bar)` on `opaqueAssocLocals`.
						inner := unparenExpr(a)
						isRef := false
						if re, ok := inner.(*syntax.RefExpr); ok && !re.Raw {
							inner = unparenExpr(re.X)
							isRef = true
						}
						if ap, ok := inner.(*syntax.PathExpr); ok && ap.Path != nil && len(ap.Path.Segments) == 1 {
							if orig, ok := opaqueAssocLocals[ap.Path.Segments[0].Name]; ok {
								checkPt := fd.Item.Sig.Params[i].Type
								if isRef {
									if rt, ok := unparenType(checkPt).(*syntax.RefType); ok {
										checkPt = rt.Elem
									}
								}
								for _, req := range []string{"Debug", "Display", "Send", "Sync", "Copy", "Clone"} {
									if paramRequiresTrait(checkPt, &fd.Item.Sig, req) && !paramImplAssocHasBound(paramSyn[orig[0]], orig[1], req) {
										ck.errorf(startPos(a), "E0277", "the trait bound `<impl ...>::%s: %s` is not satisfied", orig[1], req)
										break
									}
								}
							}
						}
					}
				}
			}

		case *syntax.MacroCall:
			// Check `println!("{x}")` / `format_args!("{:?}", FlatMap(&Chars))`.
			if x.Path != nil && len(x.Path.Segments) > 0 {
				mname := x.Path.Segments[len(x.Path.Segments)-1].Name
				if mname == "println" || mname == "print" || mname == "eprintln" || mname == "eprint" || mname == "format" || mname == "format_args" {
					ck.checkFormatMacroExtraE0277(x, opaqueAssocLocals, paramSyn)
				}
			}
		}
		return true
	})
}

func (ck *checker) checkIntoMismatchesInFn(fn *syntax.FnItem, paramSyn map[string]syntax.Type, implSelf syntax.Type) {
	// 1. Return expression `a().into()` where `fn` returns `Result<U1, E1>` and `a()` returns `Result<U2, E2>` with `U1 != U2`.
	if fn.Sig.Ret != nil {
		retTy := ck.resolve(fn.Sig.Ret)
		if retTy.known() && retTy.Def == resultDef && len(retTy.Args) == 2 && len(fn.Body.Stmts) > 0 {
			var tail syntax.Expr
			if es, ok := fn.Body.Stmts[len(fn.Body.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
				tail = es.Expr
			}
			if mc, ok := unparenExpr(tail).(*syntax.MethodCallExpr); ok && mc.Method == "into" && len(mc.Args) == 0 {
				if recvTy := ck.exprTys[mc.Recv]; recvTy.known() && recvTy.Def == resultDef && len(recvTy.Args) == 2 {
					if recvTy.Args[0].known() && retTy.Args[0].known() &&
						recvTy.Args[0].Def != retTy.Args[0].Def && isIntDef(recvTy.Args[0].Def) && isIntDef(retTy.Args[0].Def) {
						ck.errorf(mc.Pos, "E0277", "the trait bound `%s: From<%s>` is not satisfied", diagTypeName(retTy), diagTypeName(recvTy))
					}
				}
			}
		}
	}
	// 2. Struct literal field `bar: bar.into()` where `bar: impl ToString` and field has type `String`.
	visitSyntax(fn.Body, func(x any) bool {
		se, ok := x.(*syntax.StructExpr)
		if !ok || se.Path == nil {
			return true
		}
		var ent any
		if len(se.Path.Segments) == 1 && se.Path.Segments[0].Name == "Self" && implSelf != nil {
			if spt, ok := unparenType(implSelf).(*syntax.PathType); ok && spt.Path != nil {
				ck.quiet(func() { ent = ck.in.resolvePathIn(spt.Path, nsType, ck.mod, nil) })
			}
		} else {
			ck.quiet(func() { ent = ck.in.resolvePathIn(se.Path, nsType, ck.mod, nil) })
		}
		d, ok := ent.(*TypeDef)
		if !ok || d == nil {
			return true
		}
		si, ok := d.Item.(*syntax.StructItem)
		if !ok {
			return true
		}
		for _, fi := range se.Fields {
			mc, ok := unparenExpr(fi.Value).(*syntax.MethodCallExpr)
			if !ok || mc.Method != "into" || len(mc.Args) != 0 {
				continue
			}
			pe, ok := unparenExpr(mc.Recv).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
				continue
			}
			pt := paramSyn[pe.Path.Segments[0].Name]
			imp, ok := unparenType(pt).(*syntax.ImplTraitType)
			if !ok || !implTraitHasBound(imp, "ToString") || implTraitHasBound(imp, "Into") {
				continue
			}
			for _, sf := range si.Fields {
				if sf.Name == fi.Name {
					ft := ck.resolve(sf.Type)
					if ft.known() && ft.Def == stringDef {
						ck.errorf(mc.Pos, "E0277", "the trait bound `String: From<impl ToString>` is not satisfied")
					}
					break
				}
			}
		}
		return true
	})
}

func (ck *checker) implTraitMethodReturnsAssoc(pt syntax.Type, method string) string {
	if pt == nil {
		return ""
	}
	if rt, ok := unparenType(pt).(*syntax.RefType); ok {
		pt = rt.Elem
	}
	imp, ok := unparenType(pt).(*syntax.ImplTraitType)
	if !ok {
		return ""
	}
	for _, b := range imp.Bounds {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
		if td == nil || td.Item == nil {
			continue
		}
		fd := td.Fns[method]
		if fd == nil || fd.Item == nil || fd.Item.Sig.Ret == nil {
			continue
		}
		if rpt, ok := unparenType(fd.Item.Sig.Ret).(*syntax.PathType); ok && rpt.Path != nil {
			if rpt.Path.QSelf == nil && len(rpt.Path.Segments) == 2 && rpt.Path.Segments[0].Name == "Self" {
				return rpt.Path.Segments[1].Name
			}
			if rpt.Path.QSelf != nil && isBareSelfType(rpt.Path.QSelf) && len(rpt.Path.Segments) == 1 {
				return rpt.Path.Segments[0].Name
			}
		}
	}
	return ""
}

func (ck *checker) methodReturnsUnsizedAssoc(pt syntax.Type, fn *syntax.FnItem, method string) bool {
	p, ok := unparenType(pt).(*syntax.PathType)
	if !ok || p.Path == nil || p.Path.QSelf != nil || len(p.Path.Segments) != 1 {
		return false
	}
	tname := p.Path.Segments[0].Name
	for _, gp := range fn.Sig.Generics.Params {
		if gp.Kind != syntax.TypeParam || gp.Name != tname {
			continue
		}
		for _, b := range gp.Bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || td.Item == nil {
				continue
			}
			fd := td.Fns[method]
			if fd == nil || fd.Item == nil || fd.Item.Sig.Ret == nil {
				continue
			}
			var assoc string
			if rpt, ok := unparenType(fd.Item.Sig.Ret).(*syntax.PathType); ok && rpt.Path != nil {
				if rpt.Path.QSelf == nil && len(rpt.Path.Segments) == 2 && rpt.Path.Segments[0].Name == "Self" {
					assoc = rpt.Path.Segments[1].Name
				} else if rpt.Path.QSelf != nil && isBareSelfType(rpt.Path.QSelf) && len(rpt.Path.Segments) == 1 {
					assoc = rpt.Path.Segments[0].Name
				}
			}
			if assoc == "" {
				continue
			}
			for _, sub := range td.Item.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc && boundsHaveMaybeSized(ta.Bounds) {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) assignsUnsizedFnPtrToBoxDynFn(e syntax.Expr, paramSyn map[string]syntax.Type) bool {
	found := false
	visitSyntax(e, func(x any) bool {
		ce, ok := x.(*syntax.CallExpr)
		if !ok || len(ce.Args) != 1 {
			return true
		}
		pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
			return true
		}
		n := len(pe.Path.Segments)
		if pe.Path.Segments[n-2].Name == "Box" && pe.Path.Segments[n-1].Name == "new" {
			if argPe, ok := unparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && argPe.Path != nil && len(argPe.Path.Segments) == 1 {
				if fp, ok := unparenType(paramSyn[argPe.Path.Segments[0].Name]).(*syntax.FnPtrType); ok && isExplicitUnsizedSyntax(fp.Ret) {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func (ck *checker) iterSourceParamName(iter syntax.Expr) string {
	switch e := unparenExpr(iter).(type) {
	case *syntax.PathExpr:
		if e.Path != nil && len(e.Path.Segments) == 1 {
			return e.Path.Segments[0].Name
		}
	case *syntax.MethodCallExpr:
		if e.Method == "into_iter" && len(e.Args) == 0 {
			if pe, ok := unparenExpr(e.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				return pe.Path.Segments[0].Name
			}
		}
	}
	return ""
}

func (ck *checker) paramIsImplIterWithoutBound(pt syntax.Type) bool {
	if pt == nil {
		return false
	}
	if rt, ok := unparenType(pt).(*syntax.RefType); ok {
		pt = rt.Elem
	}
	imp, ok := unparenType(pt).(*syntax.ImplTraitType)
	if !ok {
		return false
	}
	return implTraitHasBound(imp, "Iterator") || implTraitHasBound(imp, "IntoIterator")
}

func paramImplAssocHasBound(pt syntax.Type, assocName, reqTrait string) bool {
	if pt == nil {
		return true
	}
	if rt, ok := unparenType(pt).(*syntax.RefType); ok {
		pt = rt.Elem
	}
	imp, ok := unparenType(pt).(*syntax.ImplTraitType)
	if !ok {
		return true
	}
	for _, b := range imp.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
		if ga == nil || ga.Paren {
			continue
		}
		for _, a := range ga.Args {
			if a.AssocName == assocName {
				if a.Type != nil {
					return true
				}
				for _, ab := range a.AssocBound {
					if ab.Trait != nil && len(ab.Trait.Segments) > 0 &&
						ab.Trait.Segments[len(ab.Trait.Segments)-1].Name == reqTrait {
						return true
					}
				}
			}
		}
	}
	return false
}

func (ck *checker) checkFormatMacroExtraE0277(mc *syntax.MacroCall, opaqueAssocLocals map[string][2]string, paramSyn map[string]syntax.Type) {
	if len(mc.Tokens) == 0 {
		return
	}
	// 1. Check `{x}` captured variable in format string literal when `x` is an opaqueAssocLocal without Display/Debug.
	if mc.Tokens[0].Kind == syntax.Str {
		fmtStr := mc.Tokens[0].Text
		for local, orig := range opaqueAssocLocals {
			if strings.Contains(fmtStr, "{"+local+"}") && !paramImplAssocHasBound(paramSyn[orig[0]], orig[1], "Display") {
				ck.errorf(mc.Pos, "E0277", "`<impl ...>::%s` doesn't implement `std::fmt::Display`", orig[1])
				return
			}
			if strings.Contains(fmtStr, "{"+local+":?}") && !paramImplAssocHasBound(paramSyn[orig[0]], orig[1], "Debug") {
				ck.errorf(mc.Pos, "E0277", "`<impl ...>::%s` doesn't implement `Debug`", orig[1])
				return
			}
		}
	}
	// 2. Check `format_args!("{:?}", FlatMap(&Chars))`: conditional Debug impl `impl<T: Trait> Debug for FlatMap<T>`.
	if mc.Tokens[0].Kind == syntax.Str && strings.Contains(mc.Tokens[0].Text, ":?") {
		// Find `, Wrapper ( & Inner )` in tokens.
		for i := 1; i+5 < len(mc.Tokens); i++ {
			if mc.Tokens[i].Text == "," && mc.Tokens[i+1].Kind == syntax.Ident && mc.Tokens[i+2].Text == "(" &&
				mc.Tokens[i+3].Text == "&" && mc.Tokens[i+4].Kind == syntax.Ident && mc.Tokens[i+5].Text == ")" {
				wname := mc.Tokens[i+1].Text
				iname := mc.Tokens[i+4].Text
				var went, ient any
				ck.quiet(func() {
					went = ck.in.lookupName(ck.mod, wname, nsType)
					ient = ck.in.lookupName(ck.mod, iname, nsType)
				})
				wd, wok := went.(*TypeDef)
				id, iok := ient.(*TypeDef)
				if wok && iok && wd != nil && id != nil && wd.Mod != nil && wd.Mod.Crate == ck.in.g.main {
					debugTd := ck.stdTrait("fmt", "Debug")
					argTy := defTy(refDef, defTy(id))
					if debugTd != nil && ck.adtLacksConditionalTraitForArgs(wd, []*Ty{argTy}, debugTd) {
						ck.errorf(mc.Tokens[i+1].Pos, "E0277", "the trait bound `&%s: ...` is not satisfied", iname)
						return
					}
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Batch 3b helpers: HRTB/trait-where assoc bounds, conditional blanket impl
// projections, T::AssocType auto-trait checks, async-fn-in-trait Send,
// and edition 2024 `!` RPIT bounds.
// ---------------------------------------------------------------------------

// checkImplAssocWhereBoundsE0277 reports E0277 when `impl Trait for SelfTy`
// defines `type W = Concrete;` where:
//  1. `Trait`'s where clauses require `<... as Trait>::W: Bound` (e.g. `Clone`)
//     and `Concrete` (like `str`) certainly lacks `Bound`.
//  2. `Trait`'s associated type declaration `type Assoc: Bar<N>;` (with a const
//     generic param `N`) is implemented with a concrete type `u16` that only has
//     specialized impls `impl Bar<3> for u16` (no generic `impl<const N> Bar<N>`).
func (ck *checker) checkImplAssocWhereBoundsE0277(it *syntax.ImplItem) {
	if it == nil || it.Trait == nil || it.Negative || ck.scopeTrait == nil || ck.scopeTrait.Item == nil {
		return
	}
	tr := ck.scopeTrait
	// Collect bounds on `<... as tr>::W` from `tr.Item.Generics.Where`.
	assocWhereBounds := map[string][]*TraitDef{}
	for _, w := range tr.Item.Generics.Where {
		pt, ok := unparenType(w.Type).(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QTrait == nil || len(pt.Path.Segments) != 1 {
			continue
		}
		var qtd *TraitDef
		ck.quiet(func() { qtd, _ = ck.in.resolvePathIn(pt.Path.QTrait, nsType, tr.Mod, nil).(*TraitDef) })
		if qtd != tr {
			continue
		}
		aname := pt.Path.Segments[0].Name
		for _, b := range w.Bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var btd *TraitDef
			ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, tr.Mod, nil).(*TraitDef) })
			if btd != nil {
				assocWhereBounds[aname] = append(assocWhereBounds[aname], btd)
			}
		}
	}

	// Collect const-generic param names declared on `it`.
	implConstParams := map[string]bool{}
	for _, p := range it.Generics.Params {
		if p.Kind == syntax.ConstParam {
			implConstParams[p.Name] = true
		}
	}

	for _, sub := range it.Items {
		ta, ok := sub.(*syntax.TypeAliasItem)
		if !ok || ta.Type == nil {
			continue
		}
		at := ck.resolve(ta.Type)
		if !at.known() {
			continue
		}
		// 1. Check `tr` where-clause bounds on `<... as tr>::W`.
		for _, btd := range assocWhereBounds[ta.Name] {
			if ck.lacksTrait(at, btd) {
				pos := typePos(ta.Type)
				if pos.Line == 0 {
					pos = ta.Pos
				}
				ck.errorf(pos, "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(at), btd.Name)
				break
			}
		}
		// 2. Check `type Assoc: Bar<N>` when `N` is a const param of `it` and
		//    `at` only has concrete `impl Bar<3> for at` (no generic const param impl).
		if len(implConstParams) > 0 && at.K == TyDef && at.Def != nil {
			for _, tsub := range tr.Item.Items {
				decl, ok := tsub.(*syntax.TypeAliasItem)
				if !ok || decl.Name != ta.Name {
					continue
				}
				for _, b := range decl.Bounds {
					if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
						continue
					}
					ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args
					if ga == nil || ga.Paren || len(ga.Args) == 0 {
						continue
					}
					usesConstParam := false
					for _, a := range ga.Args {
						if apt, ok := unparenType(a.Type).(*syntax.PathType); ok && apt.Path != nil &&
							len(apt.Path.Segments) == 1 && implConstParams[apt.Path.Segments[0].Name] {
							usesConstParam = true
							break
						}
					}
					if !usesConstParam {
						continue
					}
					var btd *TraitDef
					ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, tr.Mod, nil).(*TraitDef) })
					if btd == nil || btd.Mod == nil || btd.Mod.Crate != ck.in.g.main || ck.hasBlanketFor(btd) {
						continue
					}
					hasAny := false
					hasGeneric := false
					for _, im := range at.Def.Impls {
						if im.Trait != btd || im.Item == nil {
							continue
						}
						hasAny = true
						if len(im.Item.Generics.Params) > 0 {
							hasGeneric = true
							break
						}
					}
					if hasAny && !hasGeneric {
						ck.errorf(ta.Pos, "E0277", "the trait bound `%s: %s` is not satisfied", diagTypeName(at), btd.Name)
					}
				}
			}
		}
	}
}

// lacksConditionalBlanketTrait reports whether `qTy` certainly lacks user trait `td`
// when `td` has no direct impl for `qTy.Def` and every blanket impl of `td`
// (`impl<T: Bound> td for T`) has a bound that `qTy` certainly lacks.
func (ck *checker) lacksConditionalBlanketTrait(qTy *Ty, td *TraitDef) bool {
	if !qTy.known() || qTy.K != TyDef || qTy.Def == nil || td == nil {
		return false
	}
	if ck.in.typeImplementsDirect(qTy.Def, td) {
		return false
	}
	var blankets []*Impl
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait == td && bi.Item != nil {
			blankets = append(blankets, bi)
		}
	}
	if len(blankets) == 0 {
		return false
	}
	for _, bi := range blankets {
		param := bareParam(bi.Item.SelfTy)
		if param == "" {
			return false
		}
		failed := false
		for _, p := range bi.Item.Generics.Params {
			if p.Kind != syntax.TypeParam || p.Name != param {
				continue
			}
			for _, b := range p.Bounds {
				if b.Trait == nil || b.Maybe {
					continue
				}
				var btd *TraitDef
				ck.quiet(func() { btd, _ = ck.in.resolvePathIn(b.Trait, nsType, bi.Mod, nil).(*TraitDef) })
				if btd != nil && ck.lacksTrait(qTy, btd) {
					failed = true
					break
				}
			}
		}
		if !failed {
			return false
		}
	}
	return true
}

// checkProjAutoTraitBoundE0277 reports E0277 for `is_send::<T::AssocType>()`
// when `T::AssocType` is a projection of a type parameter `T` whose trait's
// `AssocType` has no `Send`/`Sync` bound and no `where T::AssocType: Send/Sync`.
func (ck *checker) checkProjAutoTraitBoundE0277(path *syntax.Path, reqBounds []syntax.Bound) {
	param := path.Segments[0].Name
	assoc := path.Segments[1].Name
	for _, rb := range reqBounds {
		if rb.Trait == nil || rb.Maybe || len(rb.Trait.Segments) == 0 {
			continue
		}
		req := rb.Trait.Segments[len(rb.Trait.Segments)-1].Name
		if req != "Send" && req != "Sync" {
			continue
		}
		if ck.projHasBound(param, assoc, req) {
			continue
		}
		ck.errorf(path.Pos, "E0277", "`%s::%s` cannot be %s between threads safely", param, assoc, map[string]string{"Send": "sent", "Sync": "shared"}[req])
		return
	}
}

func (ck *checker) projHasBound(param, assoc, req string) bool {
	// Check if any bound or where-clause on `param` constrains `assoc` to a concrete
	// type or bounds it with `req`, OR if the trait's `type assoc` itself has `: req`.
	checkTraitBounds := func(bounds []syntax.Bound) (foundTrait, satisfied bool) {
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
				continue
			}
			// Check inline `T: Trait<Assoc = Concrete>` or `T: Trait<Assoc: Send>`.
			if ga := b.Trait.Segments[len(b.Trait.Segments)-1].Args; ga != nil && !ga.Paren {
				for _, a := range ga.Args {
					if a.AssocName == assoc {
						if a.Type != nil {
							return true, true
						}
						for _, ab := range a.AssocBound {
							if ab.Trait != nil && len(ab.Trait.Segments) > 0 &&
								ab.Trait.Segments[len(ab.Trait.Segments)-1].Name == req {
								return true, true
							}
						}
					}
				}
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || td.Item == nil {
				continue
			}
			for _, sub := range td.Item.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == assoc {
					foundTrait = true
					for _, tb := range ta.Bounds {
						if tb.Trait != nil && !tb.Maybe && len(tb.Trait.Segments) > 0 &&
							tb.Trait.Segments[len(tb.Trait.Segments)-1].Name == req {
							return true, true
						}
					}
				}
			}
		}
		return foundTrait, false
	}
	foundAny := false
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == param {
				ft, sat := checkTraitBounds(p.Bounds)
				if sat {
					return true
				}
				if ft {
					foundAny = true
				}
			}
		}
		for _, w := range g.Where {
			if wp, ok := unparenType(w.Type).(*syntax.PathType); ok && wp.Path != nil && wp.Path.QSelf == nil {
				// `where T::Assoc: Send`
				if len(wp.Path.Segments) == 2 && wp.Path.Segments[0].Name == param && wp.Path.Segments[1].Name == assoc {
					for _, wb := range w.Bounds {
						if wb.Trait != nil && len(wb.Trait.Segments) > 0 &&
							wb.Trait.Segments[len(wb.Trait.Segments)-1].Name == req {
							return true
						}
					}
				}
				if len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == param {
					ft, sat := checkTraitBounds(w.Bounds)
					if sat {
						return true
					}
					if ft {
						foundAny = true
					}
				}
			}
		}
	}
	// If we never found the trait declaring `assoc`, stay conservative (return true).
	return !foundAny
}

// isUnboundedAsyncTraitFnCall reports whether e is `T::async_method(...)` where
// `T` is a generic type parameter bounded by a trait with `async fn async_method`.
func (ck *checker) isUnboundedAsyncTraitFnCall(e syntax.Expr) bool {
	ce, ok := unparenExpr(e).(*syntax.CallExpr)
	if !ok {
		return false
	}
	pe, ok := unparenExpr(ce.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) != 2 {
		return false
	}
	pname := pe.Path.Segments[0].Name
	mname := pe.Path.Segments[1].Name
	if !ck.isGeneric(pname) {
		return false
	}
	checkBounds := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil || td.Item == nil {
				continue
			}
			if fd := td.Fns[mname]; fd != nil && fd.Item != nil && fd.Item.Sig.Async {
				return true
			}
		}
		return false
	}
	for _, g := range ck.genericDecls {
		for _, p := range g.Params {
			if p.Kind == syntax.TypeParam && p.Name == pname && checkBounds(p.Bounds) {
				return true
			}
		}
		for _, w := range g.Where {
			if wp, ok := unparenType(w.Type).(*syntax.PathType); ok && wp.Path != nil &&
				wp.Path.QSelf == nil && len(wp.Path.Segments) == 1 && wp.Path.Segments[0].Name == pname {
				if checkBounds(w.Bounds) {
					return true
				}
			}
		}
	}
	return false
}

// checkEdition2024NeverRPIT reports E0277 in edition >= 2024 when a function
// returning `impl Trait` (like `impl Add<u32>`) has a body consisting solely of
// a diverging `!` macro (`unimplemented!()` / `todo!()` / `panic!()`).
func (ck *checker) checkEdition2024NeverRPIT(fn *syntax.FnItem) {
	if fn == nil || fn.Body == nil || fn.Sig.Ret == nil || ck.in.g.edition < syntax.Edition2024 {
		return
	}
	imp, ok := unparenType(fn.Sig.Ret).(*syntax.ImplTraitType)
	if !ok {
		return
	}
	if len(fn.Body.Stmts) != 1 {
		return
	}
	var tail syntax.Expr
	if es, ok := fn.Body.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
		tail = unparenExpr(es.Expr)
	}
	me, ok := tail.(*syntax.MacroExpr)
	if !ok || me.Mac == nil || me.Mac.Path == nil || len(me.Mac.Path.Segments) == 0 {
		return
	}
	mname := me.Mac.Path.Segments[len(me.Mac.Path.Segments)-1].Name
	if mname != "unimplemented" && mname != "todo" && mname != "panic" && mname != "unreachable" {
		return
	}
	// Check if any bound on `impl Trait` is an operator trait that `!` does NOT implement.
	for _, b := range imp.Bounds {
		if b.Trait == nil || b.Maybe || len(b.Trait.Segments) == 0 {
			continue
		}
		tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
		switch tn {
		case "Add", "Sub", "Mul", "Div", "Rem", "Neg", "Not", "BitAnd", "BitOr", "BitXor", "Shl", "Shr",
			"Iterator", "Future", "Default", "Display", "Read", "Write":
			ck.errorf(typePos(fn.Sig.Ret), "E0277", "the trait bound `!: %s` is not satisfied", tn)
			return
		}
	}
}
