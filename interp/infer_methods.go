package interp

import (
	"slices"

	"github.com/TechDufus/go-rust/syntax"
)

// Batch 4: Method and associated-item resolution checks (E0599).

var sliceOnlyAssocFns = map[string]bool{
	"iter": true, "iter_mut": true, "contains": true, "starts_with": true, "ends_with": true,
	"first": true, "last": true, "split_first": true, "split_last": true,
	"binary_search": true, "binary_search_by": true, "binary_search_by_key": true,
	"chunks": true, "chunks_mut": true, "chunks_exact": true, "chunks_exact_mut": true,
	"windows": true, "sort": true, "sort_by": true, "sort_by_key": true,
	"sort_unstable": true, "sort_unstable_by": true, "reverse": true,
	"rotate_left": true, "rotate_right": true, "get": true, "get_mut": true,
	"swap": true, "fill": true, "fill_with": true, "copy_from_slice": true,
	"clone_from_slice": true, "join": true, "concat": true, "split": true,
	"split_mut": true, "rsplit": true, "splitn": true, "len": true, "is_empty": true,
}

var vecSliceOnlyAssocFns = map[string]bool{
	"iter": true, "iter_mut": true, "contains": true, "starts_with": true, "ends_with": true,
	"first": true, "last": true, "split_first": true, "split_last": true,
	"binary_search": true, "binary_search_by": true, "binary_search_by_key": true,
	"chunks": true, "chunks_mut": true, "chunks_exact": true, "chunks_exact_mut": true,
	"windows": true, "sort": true, "sort_by": true, "sort_by_key": true,
	"sort_unstable": true, "sort_unstable_by": true, "reverse": true,
	"rotate_left": true, "rotate_right": true, "get": true, "get_mut": true,
	"swap": true, "fill": true, "fill_with": true, "copy_from_slice": true,
	"clone_from_slice": true, "join": true, "concat": true,
}

var rangeToMissingMethods = map[string]bool{
	"rev": true, "iter": true, "iter_mut": true, "into_iter": true, "next": true,
	"next_back": true, "map": true, "filter": true, "filter_map": true, "flat_map": true,
	"collect": true, "count": true, "sum": true, "product": true, "fold": true,
	"take": true, "skip": true, "enumerate": true, "zip": true, "chain": true,
	"step_by": true, "for_each": true, "any": true, "all": true, "find": true,
	"position": true, "min": true, "max": true, "cloned": true, "copied": true,
	"peekable": true, "fuse": true, "cycle": true, "nth": true, "last": true,
}

var inferFnItemMethods = map[string]bool{
	"call": true, "call_mut": true, "call_once": true,
	"clone": true, "clone_from": true, "to_owned": true, "clone_into": true,
	"eq": true, "ne": true, "cmp": true, "partial_cmp": true, "lt": true, "le": true, "gt": true, "ge": true,
	"max": true, "min": true, "clamp": true, "hash": true, "fmt": true,
	"into": true, "try_into": true, "borrow": true, "borrow_mut": true, "type_id": true,
}

var rawPtrMethods = map[string]bool{
	"is_null": true, "cast": true, "cast_const": true, "cast_mut": true,
	"addr": true, "with_addr": true, "map_addr": true,
	"expose_provenance": true, "expose_addr": true, "with_exposed_provenance": true,
	"as_ref": true, "as_mut": true, "as_uninit_ref": true, "as_uninit_mut": true,
	"as_ref_unchecked": true, "as_mut_unchecked": true,
	"offset": true, "wrapping_offset": true, "byte_offset": true, "wrapping_byte_offset": true,
	"add": true, "wrapping_add": true, "byte_add": true, "wrapping_byte_add": true,
	"sub": true, "wrapping_sub": true, "byte_sub": true, "wrapping_byte_sub": true,
	"offset_from": true, "byte_offset_from": true, "sub_ptr": true, "offset_from_unsigned": true,
	"read": true, "read_volatile": true, "read_unaligned": true,
	"write": true, "write_volatile": true, "write_unaligned": true, "write_bytes": true,
	"replace": true, "swap": true, "drop_in_place": true,
	"copy_to": true, "copy_to_nonoverlapping": true, "copy_from": true, "copy_from_nonoverlapping": true,
	"align_offset": true, "is_aligned": true, "is_aligned_to": true,
	"len": true, "is_empty": true, "as_ptr": true, "as_mut_ptr": true,
	"clone": true, "clone_from": true, "to_owned": true, "clone_into": true,
	"eq": true, "ne": true, "cmp": true, "partial_cmp": true, "lt": true, "le": true, "gt": true, "ge": true,
	"max": true, "min": true, "clamp": true, "hash": true, "fmt": true,
	"into": true, "try_into": true, "borrow": true, "borrow_mut": true, "type_id": true,
}

var boxRcArcMethods = map[string]bool{
	"into_raw": true, "from_raw": true, "leak": true, "into_inner": true, "into_pin": true,
	"pin": true, "downcast": true, "downcast_ref": true, "downcast_mut": true, "is": true,
	"clone": true, "clone_from": true, "to_owned": true, "clone_into": true,
	"as_ref": true, "as_mut": true, "deref": true, "deref_mut": true,
	"borrow": true, "borrow_mut": true, "into": true, "try_into": true, "type_id": true,
	"strong_count": true, "weak_count": true, "downgrade": true, "ptr_eq": true,
	"get_mut": true, "make_mut": true, "try_unwrap": true, "as_ptr": true,
	"eq": true, "ne": true, "cmp": true, "partial_cmp": true, "lt": true, "le": true, "gt": true, "ge": true,
	"hash": true, "fmt": true, "to_string": true,
}

var hashSetEqHashMethods = map[string]bool{
	"is_subset": true, "is_disjoint": true, "is_superset": true,
	"contains": true, "get": true, "insert": true, "replace": true,
	"remove": true, "take": true, "difference": true, "symmetric_difference": true,
	"intersection": true, "union": true,
}

var maybeUninitMethods = map[string]bool{
	"write": true, "as_ptr": true, "as_mut_ptr": true, "as_bytes": true, "as_bytes_mut": true,
	"assume_init": true, "assume_init_read": true, "assume_init_drop": true,
	"assume_init_ref": true, "assume_init_mut": true, "into_inner": true,
	"clone": true, "clone_from": true, "fmt": true, "into": true, "try_into": true,
	"borrow": true, "borrow_mut": true, "type_id": true,
}

var localKeyMethods = map[string]bool{
	"with": true, "try_with": true, "with_borrow": true, "with_borrow_mut": true,
	"get": true, "set": true, "replace": true, "take": true,
	"fmt": true, "into": true, "try_into": true, "borrow": true, "borrow_mut": true, "type_id": true,
}

var iteratorStdMethods = map[string]bool{
	"next": true, "next_chunk": true, "size_hint": true, "count": true, "last": true,
	"advance_by": true, "nth": true, "step_by": true, "chain": true, "zip": true,
	"intersperse": true, "intersperse_with": true, "map": true, "for_each": true,
	"filter": true, "filter_map": true, "enumerate": true, "peekable": true,
	"skip_while": true, "take_while": true, "map_while": true, "skip": true, "take": true,
	"scan": true, "flat_map": true, "flatten": true, "map_windows": true, "fuse": true,
	"inspect": true, "by_ref": true, "collect": true, "try_collect": true,
	"collect_into": true, "partition": true, "partition_in_place": true,
	"is_partitioned": true, "try_fold": true, "try_for_each": true, "fold": true,
	"reduce": true, "try_reduce": true, "all": true, "any": true, "find": true,
	"find_map": true, "try_find": true, "position": true, "rposition": true,
	"max": true, "min": true, "max_by_key": true, "max_by": true, "min_by_key": true,
	"min_by": true, "rev": true, "unzip": true, "copied": true, "cloned": true,
	"cycle": true, "array_chunks": true, "sum": true, "product": true,
	"cmp": true, "cmp_by": true, "partial_cmp": true, "partial_cmp_by": true,
	"eq": true, "eq_by": true, "ne": true, "lt": true, "le": true, "gt": true, "ge": true,
	"is_sorted": true, "is_sorted_by": true, "is_sorted_by_key": true, "into_iter": true,
}

var knownStdTraitMethods = map[string]map[string]bool{
	"Iterator":   iteratorStdMethods,
	"Drop":       {"drop": true},
	"Default":    {},
	"Clone":      {"clone": true, "clone_from": true},
	"Copy":       {},
	"Debug":      {"fmt": true},
	"Display":    {"fmt": true, "to_string": true},
	"PartialEq":  {"eq": true, "ne": true},
	"Eq":         {},
	"PartialOrd": {"partial_cmp": true, "lt": true, "le": true, "gt": true, "ge": true},
	"Ord":        {"cmp": true, "max": true, "min": true, "clamp": true},
	"Hash":       {"hash": true, "hash_slice": true},
	"Send":       {},
	"Sync":       {},
	"Unpin":      {},
	"Sized":      {},
	"Future":     {}, // `poll` takes `Pin<&mut Self>`, not reachable on plain `Self`
}

func universalOrTraitProvided(name string) bool {
	if name == "poll" {
		return false // Future::poll takes Pin<&mut Self>, never a plain receiver
	}
	return traitProvidedUniversal[name] || universalTable[name] != nil || universalExtra[name] != nil
}

// isImplFutureRet reports whether ret is `impl Future<...>` (possibly with
// auto-trait bounds like `+ Send`).
func isImplFutureRet(ret syntax.Type) bool {
	it, ok := ret.(*syntax.ImplTraitType)
	if !ok {
		return false
	}
	hasFuture := false
	for _, b := range it.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		name := b.Trait.Segments[len(b.Trait.Segments)-1].Name
		switch name {
		case "Future":
			hasFuture = true
		case "Send", "Sync", "Unpin", "Sized":
		default:
			return false
		}
	}
	return hasFuture
}

func traitHasAssocType(td *TraitDef, name string) bool {
	if td == nil || td.Item == nil {
		return false
	}
	for _, it := range td.Item.Items {
		if ta, ok := it.(*syntax.TypeAliasItem); ok && ta.Name == name {
			return true
		}
	}
	return false
}

func traitHasAssocValue(td *TraitDef, name string) bool {
	if td == nil {
		return false
	}
	if _, ok := td.Fns[name]; ok {
		return true
	}
	if td.Item != nil {
		for _, it := range td.Item.Items {
			if ci, ok := it.(*syntax.ConstItem); ok && ci.Name == name {
				return true
			}
		}
	}
	return false
}

func selfHasInherentValue(selfTy *Ty, name string) bool {
	if !selfTy.known() {
		return false
	}
	for _, im := range selfTy.Def.Impls {
		if im.Trait != nil {
			continue
		}
		if _, ok := im.Fns[name]; ok {
			return true
		}
		if _, ok := im.Consts[name]; ok {
			return true
		}
	}
	return false
}

// checkQSelfAssocMissing checks `<Self>::Assoc` (associated type used as a
// value) and `<&[u32]>::iter` (associated item called on a reference type).
func (ck *checker) checkQSelfAssocMissing(path *syntax.Path, qt *Ty) {
	seg := path.Segments[0]
	// `<Self>::Assoc` inside a trait impl where `Assoc` is an associated type.
	if pt, ok := path.QSelf.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
		if ck.scopeTrait != nil && traitHasAssocType(ck.scopeTrait, seg.Name) && !traitHasAssocValue(ck.scopeTrait, seg.Name) && !selfHasInherentValue(ck.selfTy, seg.Name) {
			ck.errorf(seg.Pos, "E0599", "no associated function or constant named `%s` found for %s in the current scope", seg.Name, assocTypeWord(ck.selfTy))
			return
		}
	}
	// `<&T>::iter` / `<&[u32]>::iter`: references do not autoderef for associated items.
	if qt.known() && qt.Def == refDef && sliceOnlyAssocFns[seg.Name] && !ck.in.g.userMethods[seg.Name] {
		ck.errorf(seg.Pos, "E0599", "no associated function or constant named `%s` found for reference `%s` in the current scope", seg.Name, diagTypeName(qt))
	}
}

// checkAssocTypeAsValue reports E0599 when an associated type is used in
// value position (`Self::SomeType`, `Self::Out(1)`, `T::Item`).
func (ck *checker) checkAssocTypeAsValue(path *syntax.Path) bool {
	if path.QSelf != nil || path.Global || len(path.Segments) != 2 {
		return false
	}
	head, tail := path.Segments[0], path.Segments[1]
	if head.Args != nil {
		return false
	}
	// `Self::SomeType` inside a trait impl or trait default body.
	if head.Name == "Self" && ck.scopeTrait != nil {
		if traitHasAssocType(ck.scopeTrait, tail.Name) && !traitHasAssocValue(ck.scopeTrait, tail.Name) && !selfHasInherentValue(ck.selfTy, tail.Name) {
			at := tail.Pos
			if at.Line == 0 {
				at = path.Pos
			}
			ck.errorf(at, "E0599", "no associated function or constant named `%s` found for %s in the current scope", tail.Name, assocTypeWord(ck.selfTy))
			return true
		}
	}
	// `T::Item` where T is a generic type parameter bounded by a trait with
	// associated type `Item` (e.g. `Iterator`) and no fn/const named `Item`.
	if ck.isGeneric(head.Name) {
		foundAssocType := false
		for _, g := range ck.genericDecls {
			for _, b := range paramBounds(g, head.Name) {
				if b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				var td *TraitDef
				ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
				if td == nil {
					return false
				}
				for _, tr := range ck.allSupertraits(td) {
					if traitHasAssocValue(tr, tail.Name) {
						return false
					}
					if traitHasAssocType(tr, tail.Name) || (tr.Name == "Iterator" && tail.Name == "Item") {
						foundAssocType = true
					}
				}
			}
		}
		if foundAssocType {
			at := tail.Pos
			if at.Line == 0 {
				at = path.Pos
			}
			ck.errorf(at, "E0599", "no associated function or constant named `%s` found for type parameter `%s` in the current scope", tail.Name, head.Name)
			return true
		}
	}
	return false
}

// checkExtraMissingAssoc handles `Vec::contains`, `A::partial_cmp()`, and
// `Foo::bat(())` (blanket impl with unsatisfied trait bounds).
func (ck *checker) checkExtraMissingAssoc(path *syntax.Path, ai *assocItem) bool {
	if !ck.closedCrate() || !ai.Ty.known() {
		return false
	}
	at := path.Segments[len(path.Segments)-1].Pos
	if at.Line == 0 {
		at = path.Pos
	}
	d := ai.Ty.Def
	// `Vec::contains` etc.: inherent methods of `[T]`, not `Vec<T>`.
	if d == vecDef && vecSliceOnlyAssocFns[ai.Name] && !ck.in.g.userMethods[ai.Name] {
		ck.errorf(at, "E0599", "no associated function or constant named `%s` found for struct `Vec` in the current scope", ai.Name)
		return true
	}
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main || (d.Kind != TDStruct && d.Kind != TDEnum && d.Kind != TDUnion) || d.hasRefImpls {
		return false
	}
	// `A::partial_cmp()` on a user ADT that does not implement `PartialOrd`.
	if ai.Name == "partial_cmp" && !ck.in.g.userMethods["partial_cmp"] && !ck.userAdtHasStdTrait(d, "PartialOrd") {
		ck.errorf(at, "E0599", "the associated function or constant `partial_cmp` exists for %s `%s`, but its trait bounds were not satisfied", kindWord(d), d.Name)
		return true
	}
	// `Foo::bat(())` where `bat` is ONLY provided by blanket impls whose bounds `d` lacks.
	if ck.blanketMethodBoundsUnmet(d, ai.Name, false) {
		ck.errorf(at, "E0599", "the associated function or constant `%s` exists for %s `%s`, but its trait bounds were not satisfied", ai.Name, kindWord(d), d.Name)
		return true
	}
	return false
}

// dynLacksMethodStrict checks method calls on trait objects (`dyn Trait`,
// `&dyn Trait`, `Box<dyn Trait>`) without bailing on unrelated `userMethods`.
func (ck *checker) dynLacksMethodStrict(recv, b *Ty, name string) bool {
	if !ck.closedCrate() || b == nil || b.K != TyDyn || len(b.Traits) == 0 {
		return false
	}
	if universalOrTraitProvided(name) || ck.blanketProvides(name) {
		return false
	}
	// Wrapper methods on Box<dyn T> / Rc<dyn T> / Arc<dyn T>.
	if r := stripRefs(recv); r.known() && (r.Def == boxDef || (r.Def.Kind == TDNative && (r.Def.Name == "Rc" || r.Def.Name == "Arc" || r.Def.Name == "Pin"))) {
		if boxRcArcMethods[name] {
			return false
		}
	}
	// Check if any user trait impl targets `Box<dyn ...>`, `&dyn ...`, or `dyn ...`.
	if ck.in.g.userMethods[name] {
		for _, im := range ck.in.g.userImpls {
			has := false
			if _, ok := im.Fns[name]; ok {
				has = true
			} else if im.Trait != nil && ck.in.traitDefaultFn(im.Trait, name) != nil {
				has = true
			}
			if !has {
				continue
			}
			// Check if SelfAST mentions `dyn` or `Box` or `&`.
			mentionsDyn := false
			visitSyntax(im.SelfAST, func(n any) bool {
				if _, ok := n.(*syntax.DynTraitType); ok {
					mentionsDyn = true
				}
				return !mentionsDyn
			})
			if mentionsDyn || (im.SelfDef == boxDef) {
				return false
			}
		}
	}
	isBoxed := stripRefs(recv).known() && stripRefs(recv).Def == boxDef
	for _, tr := range b.Traits {
		if tr == nil {
			return false
		}
		for _, s := range ck.allSupertraits(tr) {
			if s.Mod == nil || s.Mod.Crate != ck.in.g.main {
				ms, known := knownStdTraitMethods[s.Name]
				if !known {
					return false
				}
				if ms[name] {
					return false
				}
				continue
			}
			for _, im := range s.dynImpls {
				if _, ok := im.Fns[name]; ok {
					return false
				}
			}
			if f, ok := s.Fns[name]; ok && f != nil && f.Item != nil {
				sp := f.Item.Sig.SelfParam
				if sp == nil {
					continue // associated fn, not a method
				}
				if sp.Type != nil && !isBoxed && selfTypeNeedsWrapper(sp.Type) {
					continue // e.g. `self: Box<Self>` called on `&dyn Foo`
				}
				return false
			}
		}
	}
	return true
}

func selfTypeNeedsWrapper(t syntax.Type) bool {
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return false
	}
	last := pt.Path.Segments[len(pt.Path.Segments)-1]
	if last.Args == nil {
		return false
	}
	switch last.Name {
	case "Box", "Rc", "Arc", "Pin":
		return true
	}
	return false
}

// checkExtraMethodE0599 performs high-precision E0599 checks for receivers
// not judged by the baseline checker.
func (ck *checker) checkExtraMethodE0599(e *syntax.MethodCallExpr, recv, b *Ty) bool {
	if !ck.closedCrate() {
		return false
	}
	// 1. `(..4).rev()`, `(..=4).rev()`, `(..5).iter()`: RangeTo / RangeToInclusive is not an Iterator.
	if rx, ok := unparenExpr(e.Recv).(*syntax.RangeExpr); ok && rx.Lo == nil && rx.Hi != nil {
		if rangeToMissingMethods[e.Method] && !ck.in.g.userMethods[e.Method] {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for struct `RangeTo` in the current scope", e.Method)
			return true
		}
	}

	// 2. `self.method()` inside a trait default method where `Self` lacks the method.
	if ck.scopeTrait != nil && (ck.selfTy == nil || (ck.selfTy.K == TyParam && ck.selfTy.Name == "Self")) && isSelfPathExpr(e.Recv) {
		if ck.traitSelfLacksMethod(e.Method) {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for reference `&Self` in the current scope", e.Method)
			return true
		}
	}

	// 3. `Pin::new(&S).x()` / `Pin::new(&mut S).y()` when `Pin::new` was not typed.
	if ck.checkPinNewCallMutMismatch(e) {
		return true
	}

	// 4. `self.field.poll(cx)` inside `fn poll(self: Pin<&mut Self>, ...)` where
	// `self.field` was not typed because `Pin<&mut Self>` was not autoderefed.
	if recv == nil && e.Method == "poll" && !ck.blanketProvides("poll") {
		if ck.checkPinSelfFieldPoll(e) {
			return true
		}
	}

	// 5. `fn test(foo: impl Foo) { foo.hello(); }` (APIT parameter).
	if recv == nil {
		if ck.checkAPITMethodE0599(e) {
			return true
		}
		return false
	}

	// 4. Method called on a `TyParam` whose bounding trait only has an associated
	// function (no `self`) or arbitrary `self` wrapper (`Box<Self>`, `Arc<Self>`, `Pin<&mut Self>`).
	if b != nil && b.K == TyParam && (!recv.known() || recv.Def == refDef) {
		if ck.paramUnreachableSelf(b.Name, e.Method) {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for type parameter `%s` in the current scope", e.Method, b.Name)
			return true
		}
	}

	r := stripRefs(recv)
	if ck.checkMethodExtraWave3(e, recv, b) {
		return true
	}
	if !r.known() {
		return false
	}
	rd := r.Def

	// 5. Function item / tuple constructor (`thing.bar.foo()`).
	if rd == fnItemDef {
		if !inferFnItemMethods[e.Method] && !ck.blanketProvides(e.Method) && !ck.anyUserImplOnFnPtr(e.Method) {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for fn item in the current scope", e.Method)
			return true
		}
		return false
	}

	// 6. Raw pointer `*const T` / `*mut T` (raw pointers do NOT autoderef).
	if rd == ptrDef {
		if !rawPtrMethods[e.Method] && !ck.blanketProvides(e.Method) && !ck.anyUserImplOnPtr(e.Method) {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for raw pointer `%s` in the current scope", e.Method, diagTypeName(r))
			return true
		}
		return false
	}

	// 7. Opaque `impl Future` (`async fn foo() -> A { ... }; foo().test()`, `fut.poll(cx)`).
	if rd == futureDef {
		if !universalOrTraitProvided(e.Method) && !ck.blanketProvides(e.Method) {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for opaque type `impl Future` in the current scope", e.Method)
			return true
		}
		return false
	}

	// 8. `Option::as_deref` / `Result::as_deref` on primitive payload (`Some(42).as_deref()`).
	if (e.Method == "as_deref" || e.Method == "as_deref_mut") && (rd == optionDef || rd == resultDef) && !ck.in.g.userMethods[e.Method] {
		p := r.arg(0)
		if p == nil {
			if ie := ck.inferredExprs[e.Recv]; ie.known() && (ie.Def == optionDef || ie.Def == resultDef) {
				p = ie.arg(0)
			}
		}
		if p.known() && (isIntDef(p.Def) || isFloatDef(p.Def) || p.Def == boolDef || p.Def == charDef) {
			ck.errorf(e.Pos, "E0599", "the method `%s` exists for %s `%s`, but its trait bounds were not satisfied", e.Method, kindWord(rd), diagTypeName(r))
			return true
		}
	}

	// 9. `HashSet<T>::is_subset` etc. when `T` is a type parameter lacking `Eq` or `Hash`.
	if rd.Kind == TDNative && rd.Name == "HashSet" && hashSetEqHashMethods[e.Method] && !ck.in.g.userMethods[e.Method] {
		if p := r.arg(0); p != nil && p.K == TyParam && ck.isGeneric(p.Name) {
			eqTr := ck.stdTrait("cmp", "Eq")
			hashTr := ck.stdTrait("hash", "Hash")
			if (eqTr != nil && !ck.paramBoundsMay(p.Name, eqTr)) || (hashTr != nil && !ck.paramBoundsMay(p.Name, hashTr)) {
				ck.errorf(e.Pos, "E0599", "the method `%s` exists for struct `HashSet<%s>`, but its trait bounds were not satisfied", e.Method, p.Name)
				return true
			}
		}
	}

	// 10. `MaybeUninit<T>` / `LocalKey<T>` (neither implements `Deref`).
	if rd.Kind == TDNative && rd.Name == "MaybeUninit" && !maybeUninitMethods[e.Method] && !ck.blanketProvides(e.Method) {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for union `MaybeUninit` in the current scope", e.Method)
		return true
	}
	if rd.Kind == TDNative && rd.Name == "LocalKey" && !localKeyMethods[e.Method] && !ck.blanketProvides(e.Method) {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for struct `LocalKey` in the current scope", e.Method)
		return true
	}

	// 11. `Pin<&S>.x()` where `fn x(self: Pin<&mut Self>)` or `Pin<&mut S>.y()` where `fn y(self: Pin<&Self>)`.
	if rd.Kind == TDNative && rd.Name == "Pin" && len(r.Args) == 1 {
		if ck.pinMutMismatch(e, r.arg(0)) {
			return true
		}
	}

	// 12. Deref smart wrappers (`Box<Foo>`, `Ref<Foo>`, `RefMut<Foo>`) calling an associated fn (no `self`) on `Foo`.
	if rd == boxDef || (rd.Kind == TDNative && (rd.Name == "Ref" || rd.Name == "RefMut")) {
		if inner := r.arg(0); inner.known() && !boxRcArcMethods[e.Method] && inner.Def.Mod != nil && inner.Def.Mod.Crate == ck.in.g.main {
			if ck.onlyAssocFn(inner.Def, e.Method) {
				ck.errorf(e.Pos, "E0599", "no method named `%s` found for struct `%s` in the current scope", e.Method, diagTypeName(r))
				return true
			}
		}
	}

	// 13. `&P<Q>.partial_cmp(...)` on a user ADT that does not implement `PartialOrd`.
	if e.Method == "partial_cmp" && rd.Mod != nil && rd.Mod.Crate == ck.in.g.main &&
		(rd.Kind == TDStruct || rd.Kind == TDEnum || rd.Kind == TDUnion) &&
		!ck.in.g.userMethods["partial_cmp"] && !ck.userAdtHasStdTrait(rd, "PartialOrd") && !rd.hasRefImpls && !ck.hasDeref(rd) {
		ck.errorf(e.Pos, "E0599", "the method `partial_cmp` exists for `%s`, but its trait bounds were not satisfied", diagTypeName(recv))
		return true
	}

	// 14. User ADT checks: blanket-impl unsatisfied bounds, generic-impl unsatisfied bounds,
	// and missing methods on ADTs implementing only known std traits (`Iterator`, `Future`, `Drop`, ...).
	if rd.Mod != nil && rd.Mod.Crate == ck.in.g.main && (rd.Kind == TDStruct || rd.Kind == TDEnum || rd.Kind == TDUnion) && !rd.hasRefImpls && !ck.hasDeref(rd) {
		if ck.blanketMethodBoundsUnmet(rd, e.Method, true) {
			ck.errorf(e.Pos, "E0599", "the method `%s` exists for %s `%s`, but its trait bounds were not satisfied", e.Method, kindWord(rd), rd.Name)
			return true
		}
		if len(r.Args) > 0 && ck.traitImplBoundsUnmet(r, e.Method) {
			ck.errorf(e.Pos, "E0599", "the method `%s` exists for %s `%s`, but its trait bounds were not satisfied", e.Method, kindWord(rd), diagTypeName(r))
			return true
		}
		if !universalOrTraitProvided(e.Method) && ck.missingMethodKnownStdTraits(rd, e.Method) {
			ck.errorf(e.Pos, "E0599", "no method named `%s` found for %s `%s` in the current scope", e.Method, kindWord(rd), rd.Name)
			return true
		}
	}

	// 15. `impl dyn T { fn foo(&self) {} }` called on concrete primitive (`&42i32.foo()`).
	if rd.Kind == TDPrim && !universalOrTraitProvided(e.Method) && ck.onlyDynImplProvides(e.Method) {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for type `%s` in the current scope", e.Method, rd.Name)
		return true
	}

	// 16. `Vec<T>` / `[T; N]` / `&[T; N]` calling a user method ONLY implemented for `&[U]` / `&str`.
	if (recv.Def == vecDef || recv.Def == arrayDef || (recv.Def == refDef && recv.arg(0).known() && recv.arg(0).Def == arrayDef)) &&
		ck.in.g.userMethods[e.Method] && !universalOrTraitProvided(e.Method) && !ck.blanketProvides(e.Method) &&
		ck.onlyRefSliceImplProvides(e.Method) {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for `%s` in the current scope", e.Method, diagTypeName(recv))
		return true
	}

	return false
}

func isSelfPathExpr(e syntax.Expr) bool {
	pe, ok := unparenExpr(e).(*syntax.PathExpr)
	return ok && pe.Path != nil && pe.Path.QSelf == nil && !pe.Path.Global && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self"
}

// onlyAssocFn reports whether `name` on user ADT d is ONLY defined as an
// associated function (`SelfParam == nil`, no method with `self`), and no
// blanket impl, derive, or std trait could provide a method of that name.
func (ck *checker) onlyAssocFn(d *TypeDef, name string) bool {
	if universalOrTraitProvided(name) || ck.blanketProvides(name) || !ck.onlyUserProvides(d, name) {
		return false
	}
	foundAssoc := false
	for _, im := range d.Impls {
		f, ok := im.Fns[name]
		if !ok && im.Trait != nil {
			f = ck.in.traitDefaultFn(im.Trait, name)
		}
		if f == nil || f.Item == nil {
			continue
		}
		if f.Item.Sig.SelfParam != nil {
			return false
		}
		foundAssoc = true
	}
	return foundAssoc
}

func (ck *checker) traitSelfLacksMethod(name string) bool {
	if universalOrTraitProvided(name) || ck.blanketProvides(name) {
		return false
	}
	tr := ck.scopeTrait
	if tr == nil || tr.Item == nil {
		return false
	}
	// Check `where Self: ...` bounds on the trait or current method.
	checkSelfBounds := func(ws []syntax.WherePredicate) bool {
		for _, w := range ws {
			wt := w.Type
			for {
				rt, ok := wt.(*syntax.RefType)
				if !ok {
					break
				}
				wt = rt.Elem
			}
			if pt, ok := wt.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self" {
				for _, b := range w.Bounds {
					if b.Trait == nil {
						continue
					}
					var td *TraitDef
					ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
					if td == nil || td.Mod == nil || td.Mod.Crate != ck.in.g.main {
						return true // unknown std bound on Self
					}
					if _, ok := td.Fns[name]; ok {
						return true
					}
				}
			}
		}
		return false
	}
	if checkSelfBounds(tr.Item.Generics.Where) {
		return false
	}
	for _, g := range ck.genericDecls {
		if checkSelfBounds(g.Where) {
			return false
		}
	}
	for _, s := range ck.allSupertraits(tr) {
		if s.Mod == nil || s.Mod.Crate != ck.in.g.main {
			ms, known := knownStdTraitMethods[s.Name]
			if !known || ms[name] {
				return false
			}
			continue
		}
		if _, ok := s.Fns[name]; ok {
			return false
		}
	}
	return true
}

func (ck *checker) paramUnreachableSelf(paramName, method string) bool {
	if universalOrTraitProvided(method) || ck.blanketProvides(method) {
		return false
	}
	foundUnreachable := false
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, paramName) {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var td *TraitDef
			ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if td == nil {
				return false
			}
			for _, tr := range ck.allSupertraits(td) {
				if tr.Name == "Future" && (tr.Mod == nil || tr.Mod.Crate != ck.in.g.main) && method == "poll" {
					foundUnreachable = true
					continue
				}
				if tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
					ms, known := knownStdTraitMethods[tr.Name]
					if !known || ms[method] {
						return false
					}
					continue
				}
				if f, ok := tr.Fns[method]; ok && f != nil && f.Item != nil {
					sp := f.Item.Sig.SelfParam
					if sp == nil || (sp.Type != nil && selfTypeNeedsWrapper(sp.Type)) {
						foundUnreachable = true
					} else {
						return false
					}
				}
			}
		}
	}
	return foundUnreachable
}

// checkAPITMethodE0599 checks method calls on an `impl Trait` function parameter.
func (ck *checker) checkAPITMethodE0599(e *syntax.MethodCallExpr) bool {
	if ck.curSig == nil || universalOrTraitProvided(e.Method) || ck.blanketProvides(e.Method) {
		return false
	}
	pe, ok := unparenExpr(e.Recv).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || pe.Path.Global || len(pe.Path.Segments) != 1 {
		return false
	}
	idx := ck.varIdx(pe)
	if idx < 0 || !ck.vars[idx].param {
		return false
	}
	name := pe.Path.Segments[0].Name
	var ty syntax.Type
	for _, p := range ck.curSig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name == name {
			ty = p.Type
			break
		}
	}
	if ty == nil {
		return false
	}
	if rt, ok := ty.(*syntax.RefType); ok {
		ty = rt.Elem
	}
	it, ok := ty.(*syntax.ImplTraitType)
	if !ok {
		return false
	}
	for _, b := range it.Bounds {
		if b.Trait == nil || b.Maybe {
			continue
		}
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
		if td == nil {
			// Check well-known Fn* bounds: they have no arbitrary user methods.
			if len(b.Trait.Segments) > 0 {
				switch b.Trait.Segments[len(b.Trait.Segments)-1].Name {
				case "Fn", "FnMut", "FnOnce", "AsyncFn", "AsyncFnMut", "AsyncFnOnce":
					if inferFnItemMethods[e.Method] {
						return false
					}
					continue
				}
			}
			return false
		}
		for _, tr := range ck.allSupertraits(td) {
			if tr.Mod == nil || tr.Mod.Crate != ck.in.g.main {
				ms, known := knownStdTraitMethods[tr.Name]
				if !known || ms[e.Method] {
					return false
				}
				continue
			}
			if f, ok := tr.Fns[e.Method]; ok && f != nil && f.Item != nil {
				sp := f.Item.Sig.SelfParam
				if sp != nil && (sp.Type == nil || !selfTypeNeedsWrapper(sp.Type)) {
					return false
				}
			}
		}
	}
	ck.errorf(e.Pos, "E0599", "no method named `%s` found for type parameter `impl Trait` in the current scope", e.Method)
	return true
}

func (ck *checker) pinMutMismatch(e *syntax.MethodCallExpr, ptr *Ty) bool {
	if !ptr.known() || ptr.Def != refDef || len(ptr.Args) != 1 || !ptr.arg(0).known() {
		return false
	}
	d := ptr.arg(0).Def
	if d.Mod == nil || d.Mod.Crate != ck.in.g.main || universalOrTraitProvided(e.Method) || ck.blanketProvides(e.Method) {
		return false
	}
	foundMismatch := false
	for _, im := range d.Impls {
		f, ok := im.Fns[e.Method]
		if !ok && im.Trait != nil {
			f = ck.in.traitDefaultFn(im.Trait, e.Method)
		}
		if f == nil || f.Item == nil {
			continue
		}
		sp := f.Item.Sig.SelfParam
		if sp == nil || sp.Type == nil {
			return false
		}
		pt, ok := sp.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || pt.Path.Segments[len(pt.Path.Segments)-1].Name != "Pin" {
			return false
		}
		ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
		if ga == nil || len(ga.Args) != 1 || ga.Args[0].Type == nil {
			return false
		}
		rt, ok := ga.Args[0].Type.(*syntax.RefType)
		if !ok {
			return false
		}
		if rt.Mut == ptr.Mut {
			return false
		}
		foundMismatch = true
	}
	if foundMismatch {
		ck.errorf(e.Pos, "E0599", "no method named `%s` found for struct `Pin<%s>` in the current scope", e.Method, diagTypeName(ptr))
		return true
	}
	return false
}

func (ck *checker) userAdtHasStdTrait(d *TypeDef, traitName string) bool {
	if d.Derives[traitName] {
		return true
	}
	for _, im := range d.Impls {
		if im.Trait != nil && im.Trait.Name == traitName {
			return true
		}
	}
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Trait != nil && bi.Trait.Name == traitName {
			return true
		}
	}
	return false
}

// blanketMethodBoundsUnmet reports whether user ADT d has no inherent/direct
// provider of name, and every blanket impl providing name has a simple trait
// bound (a user trait or `Default`) that d certainly does not implement.
func (ck *checker) blanketMethodBoundsUnmet(d *TypeDef, name string, needSelf bool) bool {
	if d.hasUnresolvedTraitImpl || universalOrTraitProvided(name) {
		return false
	}
	for k := range d.Derives {
		ms, known := deriveMethods[k]
		if !known || slices.Contains(ms, name) {
			return false
		}
	}
	for _, im := range d.Impls {
		if f, ok := im.Fns[name]; ok && (!needSelf || f.HasSelf()) {
			return false
		}
		if im.Trait != nil {
			if im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.main {
				ms, known := knownStdTraitMethods[im.Trait.Name]
				if !known || ms[name] {
					return false
				}
			} else if f := ck.in.traitDefaultFn(im.Trait, name); f != nil && (!needSelf || f.HasSelf()) {
				return false
			}
		} else if im.Item != nil && im.Item.Trait != nil {
			return false // unresolved trait impl
		}
	}
	foundBlanket := false
	for _, bi := range ck.in.g.blanketImpls {
		if bi.Item == nil {
			continue
		}
		var f *FnDef
		if fn, ok := bi.Fns[name]; ok {
			f = fn
		} else if bi.Trait != nil {
			f = ck.in.traitDefaultFn(bi.Trait, name)
		}
		if f == nil || (needSelf && !f.HasSelf()) {
			continue
		}
		// Must be a blanket `impl<T: ...> Tr for T` (bare param self).
		pt, ok := bi.SelfAST.(*syntax.PathType)
		if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Args != nil {
			return false
		}
		paramName := pt.Path.Segments[0].Name
		if !ck.blanketParamUnmet(bi, paramName, d) {
			return false
		}
		foundBlanket = true
	}
	return foundBlanket
}

func (ck *checker) blanketParamUnmet(bi *Impl, paramName string, d *TypeDef) bool {
	for _, b := range paramBounds(&bi.Item.Generics, paramName) {
		if b.Trait == nil || b.Maybe || len(b.ForLifetimes) > 0 {
			continue
		}
		last := b.Trait.Segments[len(b.Trait.Segments)-1]
		if last.Args != nil {
			continue
		}
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, bi.Mod, nil).(*TraitDef) })
		if td == nil {
			continue
		}
		if td.Name == "Default" && !ck.userAdtHasStdTrait(d, "Default") {
			return true
		}
		if td.Mod != nil && td.Mod.Crate == ck.in.g.main && !ck.implementsTrait(d, td) {
			return true
		}
	}
	return false
}

// traitImplBoundsUnmet reports whether calling method `name` on `Foo<T>`
// (where `T` is a type parameter in scope) can only match a generic trait impl
// `impl<T: Bound> Tr for Foo<T>` whose bound `T` lacks in `ck.genericDecls`.
func (ck *checker) traitImplBoundsUnmet(r *Ty, name string) bool {
	d := r.Def
	if universalOrTraitProvided(name) || ck.blanketProvides(name) {
		return false
	}
	foundUnmet := false
	for _, im := range d.Impls {
		var f *FnDef
		if fn, ok := im.Fns[name]; ok {
			f = fn
		} else if im.Trait != nil {
			f = ck.in.traitDefaultFn(im.Trait, name)
		}
		if f == nil || !f.HasSelf() {
			continue
		}
		if im.Item == nil || len(im.Params) == 0 {
			return false // non-generic impl matches unconditionally
		}
		// Match impl's SelfAST generic args against r.Args.
		pt, ok := im.SelfAST.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || pt.Path.Segments[len(pt.Path.Segments)-1].Args == nil {
			return false
		}
		ga := pt.Path.Segments[len(pt.Path.Segments)-1].Args
		unmet := false
		k := 0
		for _, a := range ga.Args {
			if a.Lifetime != "" || a.AssocName != "" {
				continue
			}
			if k < len(r.Args) && a.Type != nil {
				if ap, ok := a.Type.(*syntax.PathType); ok && ap.Path != nil && len(ap.Path.Segments) == 1 && ap.Path.Segments[0].Args == nil {
					implParam := ap.Path.Segments[0].Name
					if r.Args[k] != nil && r.Args[k].K == TyParam && ck.isGeneric(r.Args[k].Name) {
						if ck.implParamBoundsUnmetByScope(&im.Item.Generics, implParam, im.Mod, r.Args[k].Name) {
							unmet = true
						}
					}
				}
			}
			k++
		}
		if !unmet {
			return false
		}
		foundUnmet = true
	}
	return foundUnmet
}

func (ck *checker) implParamBoundsUnmetByScope(implGen *syntax.Generics, implParam string, implMod *Module, scopeParam string) bool {
	for _, b := range paramBounds(implGen, implParam) {
		if b.Trait == nil || b.Maybe || len(b.ForLifetimes) > 0 {
			continue
		}
		if b.Trait.Segments[len(b.Trait.Segments)-1].Args != nil {
			continue
		}
		var td *TraitDef
		ck.quiet(func() { td, _ = ck.in.resolvePathIn(b.Trait, nsType, implMod, nil).(*TraitDef) })
		if td == nil {
			continue
		}
		if (td.Name == "Default" || (td.Mod != nil && td.Mod.Crate == ck.in.g.main)) && !ck.paramBoundsMayTransitive(scopeParam, td) {
			return true
		}
	}
	return false
}

func (ck *checker) paramBoundsMayTransitive(name string, tr *TraitDef) bool {
	if ck.paramBoundsMay(name, tr) {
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
			for _, s := range ck.allSupertraits(bt) {
				if s == tr {
					return true
				}
			}
		}
	}
	return false
}

// missingMethodKnownStdTraits extends missingMethod to user ADTs that
// implement well-known std traits (Iterator, Drop, Future, Clone, Debug, ...)
// whose method sets are completely known.
func (ck *checker) missingMethodKnownStdTraits(d *TypeDef, name string) bool {
	if d.hasRefImpls || d.hasUnresolvedTraitImpl {
		return false
	}
	for k := range d.Derives {
		ms, known := deriveMethods[k]
		if !known || slices.Contains(ms, name) {
			return false
		}
	}
	hasKnownStd := false
	for _, im := range d.Impls {
		if f, ok := im.Fns[name]; ok {
			if im.Trait != nil && im.Trait.Name == "Future" && (im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.main) && name == "poll" {
				// `std::future::Future::poll` takes `Pin<&mut Self>`, unreachable on `Self` / `&mut Self`.
				hasKnownStd = true
				continue
			}
			if f != nil && f.HasSelf() {
				return false
			}
			return false
		}
		if im.Trait == nil {
			if im.Item != nil && im.Item.Trait != nil {
				return false // unresolved trait impl (e.g. std::io::BufRead, AsRawFd)
			}
			continue
		}
		if im.Trait.Mod == nil || im.Trait.Mod.Crate != ck.in.g.main {
			ms, known := knownStdTraitMethods[im.Trait.Name]
			if !known || ms[name] {
				return false
			}
			hasKnownStd = true
			continue
		}
		if ck.in.traitDefaultFn(im.Trait, name) != nil {
			return false
		}
		for _, s := range ck.in.supertraits(im.Trait) {
			if s.Mod == nil || s.Mod.Crate != ck.in.g.main {
				ms, known := knownStdTraitMethods[s.Name]
				if !known || ms[name] {
					return false
				}
			}
		}
	}
	if !hasKnownStd {
		return false // already handled by baseline missingMethod
	}
	for _, bi := range ck.in.g.blanketImpls {
		if _, ok := bi.Fns[name]; ok {
			return false
		}
		if bi.Trait != nil && (bi.Trait.Mod == nil || bi.Trait.Mod.Crate != ck.in.g.main || ck.in.traitDefaultFn(bi.Trait, name) != nil) {
			return false
		}
	}
	return true
}

func (ck *checker) anyUserImplOnFnPtr(name string) bool {
	if !ck.in.g.userMethods[name] {
		return false
	}
	for _, im := range ck.in.g.userImpls {
		if _, ok := im.Fns[name]; !ok && (im.Trait == nil || ck.in.traitDefaultFn(im.Trait, name) == nil) {
			continue
		}
		if _, isFn := im.SelfAST.(*syntax.FnPtrType); isFn {
			return true
		}
	}
	return false
}

func (ck *checker) anyUserImplOnPtr(name string) bool {
	if !ck.in.g.userMethods[name] {
		return false
	}
	for _, im := range ck.in.g.userImpls {
		if _, ok := im.Fns[name]; !ok && (im.Trait == nil || ck.in.traitDefaultFn(im.Trait, name) == nil) {
			continue
		}
		if _, isPtr := im.SelfAST.(*syntax.PtrType); isPtr {
			return true
		}
	}
	return false
}

// onlyDynImplProvides reports whether `name` is provided ONLY by `impl dyn T`
// blocks in the user crate (and not by any concrete/blanket/std impl).
func (ck *checker) onlyDynImplProvides(name string) bool {
	if !ck.in.g.userMethods[name] || ck.blanketProvides(name) {
		return false
	}
	if len(stdSigs()[name]) > 0 {
		return false
	}
	foundDyn := false
	for _, im := range ck.in.g.userImpls {
		has := false
		if _, ok := im.Fns[name]; ok {
			has = true
		} else if im.Trait != nil && ck.in.traitDefaultFn(im.Trait, name) != nil {
			has = true
		}
		if !has {
			continue
		}
		if _, isDyn := im.SelfAST.(*syntax.DynTraitType); isDyn {
			foundDyn = true
		} else {
			return false
		}
	}
	if !foundDyn {
		seen := map[*Module]bool{}
		var walkMod func(m *Module)
		walkMod = func(m *Module) {
			if m == nil || seen[m] {
				return
			}
			seen[m] = true
			for _, ent := range m.Types {
				switch x := ent.(type) {
				case *TraitDef:
					for _, im := range x.dynImpls {
						if _, ok := im.Fns[name]; ok {
							foundDyn = true
						}
					}
				case *Module:
					if x.Crate == ck.in.g.main {
						walkMod(x)
					}
				}
			}
		}
		walkMod(ck.in.g.main.Root)
	}
	return foundDyn
}

// onlyRefSliceImplProvides reports whether every user impl providing `name`
// is on `&[T]` / `&mut [T]` / `&str` AND takes `&self` / `&mut self` (requiring
// a second autoref that method resolution never performs for Vec / [T; N]).
func (ck *checker) onlyRefSliceImplProvides(name string) bool {
	found := false
	for _, im := range ck.in.g.userImpls {
		f, ok := im.Fns[name]
		if !ok && im.Trait != nil {
			f = ck.in.traitDefaultFn(im.Trait, name)
		}
		if f == nil || f.Item == nil {
			continue
		}
		sp := f.Item.Sig.SelfParam
		if sp == nil || !sp.Ref || sp.Type != nil {
			return false // `fn foo(self)` on `&[T]` IS reachable via Vec -> [T] -> &[T]
		}
		rt, ok := im.SelfAST.(*syntax.RefType)
		if !ok {
			return false
		}
		switch elem := rt.Elem.(type) {
		case *syntax.SliceType:
			found = true
		case *syntax.PathType:
			if elem.Path != nil && len(elem.Path.Segments) == 1 && elem.Path.Segments[0].Name == "str" {
				found = true
			} else {
				return false
			}
		default:
			return false
		}
	}
	return found
}

// checkPinNewCallMutMismatch handles `Pin::new(&S).x()` when `fn x(self: Pin<&mut Self>)`
// and `Pin::new(&mut S).y()` when `fn y(self: Pin<&Self>)`.
func (ck *checker) checkPinNewCallMutMismatch(e *syntax.MethodCallExpr) bool {
	call, ok := unparenExpr(e.Recv).(*syntax.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	pe, ok := unparenExpr(call.Fn).(*syntax.PathExpr)
	if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) < 2 {
		return false
	}
	n := len(pe.Path.Segments)
	if pe.Path.Segments[n-2].Name != "Pin" || pe.Path.Segments[n-1].Name != "new" {
		return false
	}
	argTy := ck.exprTys[call.Args[0]]
	return ck.pinMutMismatch(e, argTy)
}

// checkPinSelfFieldPoll handles `self.field.poll(cx)` inside `impl Future`
// where `self: Pin<&mut Self>` and `self.field` is a non-Pin field.
func (ck *checker) checkPinSelfFieldPoll(e *syntax.MethodCallExpr) bool {
	fe, ok := unparenExpr(e.Recv).(*syntax.FieldExpr)
	if !ok || !isSelfPathExpr(fe.X) || !ck.selfTy.known() {
		return false
	}
	d := ck.selfTy.Def
	i, ok := d.FieldIdx[fe.Name]
	if !ok {
		return false
	}
	ft := ck.fieldTy(d, &d.Fields[i], nil)
	if ft == nil {
		return false
	}
	if ft.K == TyParam {
		if ck.paramUnreachableSelf(ft.Name, "poll") {
			ck.errorf(e.Pos, "E0599", "no method named `poll` found for type parameter `%s` in the current scope", ft.Name)
			return true
		}
		return false
	}
	if ft.known() && ft.Def.Mod != nil && ft.Def.Mod.Crate == ck.in.g.main {
		if ck.missingMethodKnownStdTraits(ft.Def, "poll") {
			ck.errorf(e.Pos, "E0599", "no method named `poll` found for %s `%s` in the current scope", kindWord(ft.Def), ft.Def.Name)
			return true
		}
	}
	return false
}
