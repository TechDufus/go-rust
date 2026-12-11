package mir

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// The ordered / bulk API of HashMap, HashSet, BTreeMap and BTreeSet. The
// edge, lookup-by-key and extract operations are runtime intrinsics over the
// indexed storage (codegen/c/emit_hashed_ops.go); everything else (range,
// retain, split_off, set algebra, ...) is a Rust template over `iter()`.

func refTy(t *Type, mut bool) *Type { return &Type{Kind: TyRef, Elem: t, Mut: mut} }

// keyHint is the type a lookup key argument `&Q` is expected to have for a
// map keyed by keyTy.
func keyHint(keyTy *Type) *Type {
	if keyTy.Kind == TyStr || keyTy.Kind == TySlice || keyTy.Kind == TyRef {
		return keyTy
	}
	return refTy(keyTy, false)
}

// mapKeyArg lowers the key argument `&Q` of a lookup into a value of the
// map's key type.
func (fb *fnBuilder) mapKeyArg(arg syntax.Expr, keyTy *Type) Operand {
	k := fb.lowerExpr(arg, keyHint(keyTy))
	if k.Type() != nil && k.Type().Kind == TyRef && keyTy.Kind != TyRef {
		k = fb.coerce(k, k.Type().Elem)
	}
	if keyTy.Kind == TyString && k.Type() != nil && k.Type().Kind == TyStr {
		st := fb.newTemp(StringTy)
		fb.emitAssign(st, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_from_str", Elems: []Operand{k}, Type: StringTy})
		k = Operand{Kind: OpCopy, Place: st}
	}
	return fb.coerce(fb.wrapBorrowedKey(k, keyTy), keyTy)
}

// extractMasked removes from the map or set at base the entries whose flag in
// mask (a `&Vec<bool>` indexed by rank in key order; nil for all) is set and
// returns them, in key order, as a Vec of (K, V) pairs / elements.
func (fb *fnBuilder) extractMasked(base Place, bty *Type, mask *Operand) Operand {
	var vt *Type
	intr := "hashset_extract"
	if bty.Kind == TyHashMap {
		vt = &Type{Kind: TyVec, Elem: &Type{Kind: TyTuple, Elems: []*Type{bty.Key, bty.Val}}}
		intr = "hashmap_extract"
	} else {
		vt = &Type{Kind: TyVec, Elem: bty.Elem}
	}
	elems := []Operand{{Kind: OpCopy, Place: fb.refOfPlace(base, true)}}
	if mask != nil {
		elems = append(elems, *mask)
	}
	out := fb.newTemp(vt)
	fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: elems, Type: vt})
	return Operand{Kind: OpCopy, Place: out}
}

// dropOwned drops op at once (a template's owned binding goes out of scope).
func (fb *fnBuilder) dropOwned(op Operand, pos syntax.Pos) {
	fb.lowerTemplate(`{ }`, []tmplBind{{"__x", op}}, nil, UnitTy, pos)
}

func (fb *fnBuilder) newMapSetLike(bty *Type) Operand {
	intr := "hashmap_new"
	if bty.Kind == TyHashSet {
		intr = "hashset_new"
	}
	out := fb.newTemp(bty)
	fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Type: bty})
	return Operand{Kind: OpCopy, Place: out}
}

func (fb *fnBuilder) lowerMapSetMethod(base Place, bty *Type, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	isMap := bty.Kind == TyHashMap
	nargs := len(e.Args)
	ref := func(mut bool) Operand { return Operand{Kind: OpCopy, Place: fb.refOfPlace(base, mut)} }
	bind := func(name string, mut bool) tmplBind { return tmplBind{name, ref(mut)} }
	var elemTy *Type // what iter() yields per entry
	if isMap {
		elemTy = &Type{Kind: TyTuple, Elems: []*Type{refTy(bty.Key, false), refTy(bty.Val, false)}}
	} else {
		elemTy = refTy(bty.Elem, false)
	}
	switch e.Method {
	case "first_key_value", "last_key_value", "first", "last":
		if nargs != 0 || isMap != strings.HasSuffix(e.Method, "key_value") {
			return Operand{}, false
		}
		which := "first"
		if strings.HasPrefix(e.Method, "last") {
			which = "last"
		}
		ot := &Type{Kind: TyOption, Elem: elemTy}
		intr := "hashset_edge"
		if isMap {
			intr = "hashmap_edge"
		}
		out := fb.newTemp(ot)
		fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, AggName: which, Elems: []Operand{ref(false)}, Type: ot})
		return Operand{Kind: OpCopy, Place: out}, true
	case "pop_first", "pop_last":
		if nargs != 0 {
			return Operand{}, false
		}
		var item *Type
		intr := "hashset_pop_edge"
		item = bty.Elem
		if isMap {
			intr = "hashmap_pop_edge"
			item = &Type{Kind: TyTuple, Elems: []*Type{bty.Key, bty.Val}}
		}
		ot := &Type{Kind: TyOption, Elem: item}
		which := "first"
		if e.Method == "pop_last" {
			which = "last"
		}
		out := fb.newTemp(ot)
		fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, AggName: which, Elems: []Operand{ref(true)}, Type: ot})
		return Operand{Kind: OpCopy, Place: out}, true
	case "get_key_value", "remove_entry", "take":
		if nargs != 1 || isMap == (e.Method == "take") {
			return Operand{}, false
		}
		k := fb.mapKeyArg(e.Args[0], keyOf(bty))
		var ot *Type
		var intr string
		switch {
		case e.Method == "get_key_value":
			ot, intr = &Type{Kind: TyOption, Elem: elemTy}, "hashmap_get_entry"
		case isMap:
			ot, intr = &Type{Kind: TyOption, Elem: &Type{Kind: TyTuple, Elems: []*Type{bty.Key, bty.Val}}}, "hashmap_remove_entry"
		default:
			ot, intr = &Type{Kind: TyOption, Elem: bty.Elem}, "hashset_take"
		}
		out := fb.newTemp(ot)
		fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{ref(e.Method != "get_key_value"), k}, Type: ot})
		return Operand{Kind: OpCopy, Place: out}, true
	case "get":
		if isMap || nargs != 1 {
			return Operand{}, false
		}
		k := fb.mapKeyArg(e.Args[0], bty.Elem)
		ot := &Type{Kind: TyOption, Elem: refTy(bty.Elem, false)}
		out := fb.newTemp(ot)
		fb.emitAssign(out, Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_get", Elems: []Operand{ref(false), k}, Type: ot})
		return Operand{Kind: OpCopy, Place: out}, true
	case "replace":
		if isMap || nargs != 1 {
			return Operand{}, false
		}
		v := fb.coerce(fb.lowerExpr(e.Args[0], bty.Elem), bty.Elem)
		return fb.lowerTemplate(`{ let __o = __s.take(&__v); __s.insert(__v); __o }`, []tmplBind{bind("__s", true), {"__v", v}}, nil, &Type{Kind: TyOption, Elem: bty.Elem}, e.Pos), true
	case "retain":
		if nargs != 1 {
			return Operand{}, false
		}
		var src string
		if isMap {
			src = `{ let __f = (); let mut __mask = Vec::new(); for (__k, __v) in __m.iter_mut() { __mask.push(!__f(__k, __v)); } __mask }`
		} else {
			src = `{ let __f = (); let mut __mask = Vec::new(); for __k in __m.iter() { __mask.push(!__f(__k)); } __mask }`
		}
		mask := fb.lowerTemplate(src, []tmplBind{bind("__m", true)}, map[string]syntax.Expr{"__f": e.Args[0]}, &Type{Kind: TyVec, Elem: BoolTy}, e.Pos)
		mp := fb.toPlace(mask)
		mref := Operand{Kind: OpCopy, Place: fb.refOfPlace(mp, false)}
		removed := fb.extractMasked(base, bty, &mref)
		fb.dropOwned(removed, e.Pos)
		fb.dropOwned(Operand{Kind: OpCopy, Place: mp}, e.Pos)
		return fb.unitOp(), true
	case "drain":
		if nargs != 0 {
			return Operand{}, false
		}
		return fb.extractMasked(base, bty, nil), true
	case "into_keys":
		if nargs != 0 || !isMap {
			return Operand{}, false
		}
		return fb.lowerTemplate(`{ let mut __o = Vec::new(); for (__k, __v) in __m { __o.push(__k); } __o }`, []tmplBind{{"__m", Operand{Kind: OpCopy, Place: base}}}, nil, &Type{Kind: TyVec, Elem: bty.Key}, e.Pos), true
	case "split_off":
		if nargs != 1 {
			return Operand{}, false
		}
		k := fb.mapKeyArg(e.Args[0], keyOf(bty))
		kp := fb.toPlace(k)
		var src string
		if isMap {
			src = `{ let mut __mask = Vec::new(); for (__k, __v) in __m.iter() { __mask.push(!(*__k < *__key)); } __mask }`
		} else {
			src = `{ let mut __mask = Vec::new(); for __k in __m.iter() { __mask.push(!(*__k < *__key)); } __mask }`
		}
		keyRef := Operand{Kind: OpCopy, Place: fb.refOfPlace(kp, false)}
		mask := fb.lowerTemplate(src, []tmplBind{bind("__m", false), {"__key", keyRef}}, nil, &Type{Kind: TyVec, Elem: BoolTy}, e.Pos)
		mp := fb.toPlace(mask)
		mref := Operand{Kind: OpCopy, Place: fb.refOfPlace(mp, false)}
		moved := fb.extractMasked(base, bty, &mref)
		fb.dropOwned(Operand{Kind: OpCopy, Place: mp}, e.Pos)
		fresh := fb.newMapSetLike(bty)
		var fill string
		if isMap {
			fill = `{ for (__k, __x) in __v { __n.insert(__k, __x); } __n }`
		} else {
			fill = `{ for __k in __v { __n.insert(__k); } __n }`
		}
		return fb.lowerTemplate(fill, []tmplBind{{"__n", fresh}, {"__v", moved}}, nil, bty, e.Pos), true
	case "append":
		if nargs != 1 {
			return Operand{}, false
		}
		other := fb.lowerExpr(e.Args[0], refTy(bty, true))
		ot := other.Type()
		if ot == nil || ot.Kind != TyRef || ot.Elem == nil || ot.Elem.Kind != bty.Kind {
			return Operand{}, false
		}
		op := fb.toPlace(other)
		moved := fb.extractMasked(fb.derefPlace(op), bty, nil)
		var fill string
		if isMap {
			fill = `{ for (__k, __x) in __v { __s.insert(__k, __x); } }`
		} else {
			fill = `{ for __k in __v { __s.insert(__k); } }`
		}
		fb.lowerTemplate(fill, []tmplBind{bind("__s", true), {"__v", moved}}, nil, UnitTy, e.Pos)
		return fb.unitOp(), true
	case "range", "range_mut":
		if nargs != 1 {
			return Operand{}, false
		}
		return fb.lowerRange(base, bty, e, ref)
	case "union", "intersection", "difference", "symmetric_difference", "is_subset", "is_superset", "is_disjoint":
		if isMap || nargs != 1 {
			return Operand{}, false
		}
		return fb.lowerSetAlgebra(base, bty, e, bind)
	}
	return Operand{}, false
}

func keyOf(t *Type) *Type {
	if t.Kind == TyHashSet {
		return t.Elem
	}
	return t.Key
}

// lowerRange lowers `range` / `range_mut` of a map or set: the entries whose
// key lies in the bounds of the argument, in key order, after rustc's checks
// of the bounds (start after end; equal and both excluded).
func (fb *fnBuilder) lowerRange(base Place, bty *Type, e *syntax.MethodCallExpr, ref func(bool) Operand) (Operand, bool) {
	isMap := bty.Kind == TyHashMap
	mut := e.Method == "range_mut"
	kind := "BTreeMap"
	if !isMap {
		kind = "BTreeSet"
	}
	iter, pat, item := "iter", "__k", "__k"
	if isMap {
		pat, item = "(__k, __v)", "(__k, __v)"
		if mut {
			iter = "iter_mut"
		}
	}
	keyTy := keyOf(bty)
	full := false
	if rg, ok := unwrapParens(e.Args[0]).(*syntax.RangeExpr); ok && rg.Lo == nil && rg.Hi == nil {
		full = true
	}
	resItem := refTy(keyTy, false)
	if isMap {
		valRef := refTy(bty.Val, mut)
		resItem = &Type{Kind: TyTuple, Elems: []*Type{refTy(keyTy, false), valRef}}
	}
	resTy := &Type{Kind: TyVec, Elem: resItem}
	if full {
		src := fmt.Sprintf(`{ let mut __o = Vec::new(); for %s in __m.%s() { __o.push(%s); } __o }`, pat, iter, item)
		return fb.lowerTemplate(src, []tmplBind{{"__m", ref(mut)}}, nil, resTy, e.Pos), true
	}
	r := fb.lowerExpr(e.Args[0], nil)
	if r.Type() == nil {
		return Operand{}, false
	}
	rp := fb.toPlace(r)
	src := fmt.Sprintf(`{
match (__r.start_bound(), __r.end_bound()) {
    (std::ops::Bound::Excluded(__s), std::ops::Bound::Excluded(__e)) => { if *__s == *__e { panic!("range start and end are equal and excluded in %[1]s"); } }
    (std::ops::Bound::Included(__s), std::ops::Bound::Included(__e)) => { if *__s > *__e { panic!("range start is greater than range end in %[1]s"); } }
    (std::ops::Bound::Included(__s), std::ops::Bound::Excluded(__e)) => { if *__s > *__e { panic!("range start is greater than range end in %[1]s"); } }
    (std::ops::Bound::Excluded(__s), std::ops::Bound::Included(__e)) => { if *__s > *__e { panic!("range start is greater than range end in %[1]s"); } }
    _ => {}
}
let mut __o = Vec::new();
for %[2]s in __m.%[3]s() {
    let __lo = match __r.start_bound() { std::ops::Bound::Included(__s) => !(*__k < *__s), std::ops::Bound::Excluded(__s) => *__k > *__s, std::ops::Bound::Unbounded => true };
    let __hi = match __r.end_bound() { std::ops::Bound::Included(__e) => !(*__k > *__e), std::ops::Bound::Excluded(__e) => *__k < *__e, std::ops::Bound::Unbounded => true };
    if __lo && __hi { __o.push(%[4]s); }
}
__o }`, kind, pat, iter, item)
	rref := Operand{Kind: OpCopy, Place: fb.refOfPlace(rp, false)}
	return fb.lowerTemplate(src, []tmplBind{{"__m", ref(mut)}, {"__r", rref}}, nil, resTy, e.Pos), true
}

// lowerSetAlgebra lowers the iterator-returning set operations (their
// results come out in key order: shared elements from self) and the
// subset / superset / disjoint predicates.
func (fb *fnBuilder) lowerSetAlgebra(base Place, bty *Type, e *syntax.MethodCallExpr, bind func(string, bool) tmplBind) (Operand, bool) {
	other := fb.lowerExpr(e.Args[0], refTy(bty, false))
	if ot := other.Type(); ot == nil || ot.Kind != TyRef || ot.Elem == nil || ot.Elem.Kind != TyHashSet {
		return Operand{}, false
	}
	itemTy := refTy(bty.Elem, false)
	vecTy := &Type{Kind: TyVec, Elem: itemTy}
	binds := []tmplBind{bind("__a", false), {"__b", other}}
	var src string
	var res *Type
	switch e.Method {
	case "intersection":
		src = `{ let mut __o = Vec::new(); for __x in __a.iter() { if __b.contains(__x) { __o.push(__x); } } __o }`
		res = vecTy
	case "difference":
		src = `{ let mut __o = Vec::new(); for __x in __a.iter() { if !__b.contains(__x) { __o.push(__x); } } __o }`
		res = vecTy
	case "union", "symmetric_difference":
		// A scratch set of references: its iteration is key order, the
		// first reference stored (self's) stays.
		scratch := fb.newMapSetLike(&Type{Kind: TyHashSet, Elem: itemTy})
		binds = append(binds, tmplBind{"__u", scratch})
		if e.Method == "union" {
			src = `{ for __x in __a.iter() { __u.insert(__x); } for __x in __b.iter() { __u.insert(__x); } __u.into_iter() }`
		} else {
			src = `{ for __x in __a.iter() { if !__b.contains(__x) { __u.insert(__x); } } for __x in __b.iter() { if !__a.contains(__x) { __u.insert(__x); } } __u.into_iter() }`
		}
		res = vecTy
	case "is_subset":
		src = `{ let mut __ok = true; for __x in __a.iter() { if !__b.contains(__x) { __ok = false; } } __ok }`
		res = BoolTy
	case "is_superset":
		src = `{ let mut __ok = true; for __x in __b.iter() { if !__a.contains(__x) { __ok = false; } } __ok }`
		res = BoolTy
	case "is_disjoint":
		src = `{ let mut __ok = true; for __x in __a.iter() { if __b.contains(__x) { __ok = false; } } __ok }`
		res = BoolTy
	default:
		return Operand{}, false
	}
	return fb.lowerTemplate(src, binds, nil, res, e.Pos), true
}

// sortedSetView materializes the set at p as a Vec in key order: `&T` items
// when byRef, the elements themselves otherwise.
func (fb *fnBuilder) sortedSetView(p Place, byRef bool) Place {
	elem, intr := p.Type.Elem, "hashset_into_iter"
	if byRef {
		elem, intr = refTy(p.Type.Elem, false), "hashset_iter"
	}
	vt := &Type{Kind: TyVec, Elem: elem}
	tmp := fb.newTemp(vt)
	fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(p, false)}}, Type: vt})
	return tmp
}

// fillMapSet builds a fresh map or set of type st from every item of src (an
// array, Vec or iterator value): `HashSet::from([..])`, `.into()`,
// `from_iter`.
func (fb *fnBuilder) fillMapSet(src Operand, st *Type, pos syntax.Pos) Operand {
	fresh := fb.newMapSetLike(st)
	var body string
	if st.Kind == TyHashMap {
		body = `{ for (__k, __v) in __src { __s.insert(__k, __v); } __s }`
	} else {
		body = `{ for __x in __src { __s.insert(__x); } __s }`
	}
	return fb.lowerTemplate(body, []tmplBind{{"__s", fresh}, {"__src", src}}, nil, st, pos)
}

// lowerMapSetFrom lowers `HashSet::from(x)` / `HashSet::from_iter(x)` (and the
// map and BTree forms): the collection holds the items of x.
func (fb *fnBuilder) lowerMapSetFrom(p *syntax.Path, kind TypeKind, args []syntax.Expr, want *Type, pos syntax.Pos) (Operand, bool) {
	if len(args) != 1 {
		return Operand{}, false
	}
	var st *Type
	if want != nil && want.Kind == kind {
		st = want
	} else if seg := p.Segments[len(p.Segments)-2]; seg.Args != nil && len(seg.Args.Args) > 0 {
		var ts []*Type
		for _, a := range seg.Args.Args {
			if a.Type == nil {
				return Operand{}, false
			}
			ts = append(ts, fb.l.resolveType(a.Type, fb.mod, fb.selfTy, fb.tyArgs))
		}
		if kind == TyHashSet && len(ts) >= 1 {
			st = &Type{Kind: TyHashSet, Elem: ts[0]}
		} else if kind == TyHashMap && len(ts) >= 2 {
			st = &Type{Kind: TyHashMap, Key: ts[0], Val: ts[1]}
		}
	}
	var hint *Type
	if st != nil {
		item := st.Elem
		if kind == TyHashMap {
			item = &Type{Kind: TyTuple, Elems: []*Type{st.Key, st.Val}}
		}
		hint = &Type{Kind: TyArray, Elem: item}
	}
	src := fb.lowerExpr(args[0], hint)
	if src.Type() == nil {
		return Operand{}, false
	}
	if st == nil {
		var item *Type
		switch t := src.Type(); t.Kind {
		case TyArray, TyVec, TySlice:
			item = t.Elem
		default:
			return Operand{}, false
		}
		if kind == TyHashSet {
			st = &Type{Kind: TyHashSet, Elem: item}
		} else if item.Kind == TyTuple && len(item.Elems) == 2 {
			st = &Type{Kind: TyHashMap, Key: item.Elems[0], Val: item.Elems[1]}
		} else {
			return Operand{}, false
		}
	}
	return fb.fillMapSet(src, st, pos), true
}

// collectionTypeOfItems is the map (kind TyHashMap, items `(K, V)`) or set
// type holding the items of the Vec vt, or nil when vt is not such a Vec.
func collectionTypeOfItems(kind TypeKind, vt *Type) *Type {
	if vt == nil || vt.Kind != TyVec || vt.Elem == nil {
		return nil
	}
	if kind == TyHashSet {
		return &Type{Kind: TyHashSet, Elem: vt.Elem}
	}
	if it := vt.Elem; it.Kind == TyTuple && len(it.Elems) == 2 {
		return &Type{Kind: TyHashMap, Key: it.Elems[0], Val: it.Elems[1]}
	}
	return nil
}

// mapSetAnnotationHint is the placeholder type a `let x: HashSet<_> =
// it.collect()` hands the collect lowering (a map or set whose element
// types come from the items), or nil.
func mapSetAnnotationHint(ann syntax.Type, init syntax.Expr) *Type {
	pt, ok := ann.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || !containsInfer(ann) {
		return nil
	}
	mc, ok := unwrapParens(init).(*syntax.MethodCallExpr)
	if !ok || mc.Method != "collect" || len(mc.Args) != 0 || mc.Turbo != nil {
		return nil
	}
	switch pt.Path.Segments[len(pt.Path.Segments)-1].Name {
	case "HashMap", "BTreeMap":
		return &Type{Kind: TyHashMap, Key: StrTy, Val: I32Ty}
	case "HashSet", "BTreeSet":
		return &Type{Kind: TyHashSet, Elem: I32Ty}
	}
	return nil
}

// lowerSetOperator lowers `&a | &b`, `&a & &b`, `&a - &b` and `&a ^ &b` on
// two set references: a new set of clones of the resulting elements.
func (fb *fnBuilder) lowerSetOperator(op string, l, r Operand, pos syntax.Pos) (Operand, bool) {
	lt, rt := l.Type(), r.Type()
	if lt == nil || rt == nil || lt.Kind != TyRef || rt.Kind != TyRef || lt.Elem == nil || rt.Elem == nil || lt.Elem.Kind != TyHashSet || rt.Elem.Kind != TyHashSet {
		return Operand{}, false
	}
	var body string
	switch op {
	case "|":
		body = `{ for __x in __a.iter() { __n.insert(__x.clone()); } for __x in __b.iter() { __n.insert(__x.clone()); } __n }`
	case "&":
		body = `{ for __x in __a.iter() { if __b.contains(__x) { __n.insert(__x.clone()); } } __n }`
	case "-":
		body = `{ for __x in __a.iter() { if !__b.contains(__x) { __n.insert(__x.clone()); } } __n }`
	case "^":
		body = `{ for __x in __a.iter() { if !__b.contains(__x) { __n.insert(__x.clone()); } } for __x in __b.iter() { if !__a.contains(__x) { __n.insert(__x.clone()); } } __n }`
	default:
		return Operand{}, false
	}
	st := lt.Elem
	fresh := fb.newMapSetLike(st)
	return fb.lowerTemplate(body, []tmplBind{{"__a", l}, {"__b", r}, {"__n", fresh}}, nil, st, pos), true
}

// collParamHint is the placeholder hint (a default-element map or set, behind
// the parameter's reference if it has one) for a parameter typed as a map or
// set of a still-unbound generic type.
func collParamHint(pTy syntax.Type, unbound map[string]bool, sub map[string]*Type) *Type {
	ref, mut := false, false
	if rt, ok := pTy.(*syntax.RefType); ok {
		ref, mut, pTy = true, rt.Mut, rt.Elem
	}
	pt, ok := pTy.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || !mentionsUnboundParam(pTy, unbound, sub) {
		return nil
	}
	var h *Type
	switch pt.Path.Segments[len(pt.Path.Segments)-1].Name {
	case "HashMap", "BTreeMap":
		h = &Type{Kind: TyHashMap, Key: StrTy, Val: I32Ty}
	case "HashSet", "BTreeSet":
		h = &Type{Kind: TyHashSet, Elem: I32Ty}
	default:
		return nil
	}
	if ref {
		return &Type{Kind: TyRef, Elem: h, Mut: mut}
	}
	return h
}

// lowerSetCompare lowers `<`, `<=`, `>`, `>=` on two sets (or references to
// them): lexicographic over the elements in order, as BTreeSet's PartialOrd.
func (fb *fnBuilder) lowerSetCompare(op string, l, r Operand, pos syntax.Pos) (Operand, bool) {
	asRef := func(o Operand) (Operand, bool) {
		t := o.Type()
		for t != nil && t.Kind == TyRef && t.Elem != nil && t.Elem.Kind == TyRef {
			o = Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(o))}
			t = o.Type()
		}
		switch {
		case t != nil && t.Kind == TyRef && t.Elem != nil && t.Elem.Kind == TyHashSet:
			return o, true
		case t != nil && t.Kind == TyHashSet:
			return Operand{Kind: OpCopy, Place: fb.refOfPlace(fb.toPlace(o), false)}, true
		}
		return o, false
	}
	lr, ok1 := asRef(l)
	rr, ok2 := asRef(r)
	if !ok1 || !ok2 {
		return Operand{}, false
	}
	body := fmt.Sprintf("{ let __c = %s; __c %s 0i32 }", setKeyCmpBody, op)
	return fb.lowerTemplate(body, []tmplBind{{"__a", lr}, {"__b", rr}}, nil, BoolTy, pos), true
}

// collectKindFix retypes the Vec a `let h: BinaryHeap<_> = it.collect()` (or
// VecDeque) collected into: the annotation has `_`, so the collect lowering
// saw no type; a heap is rebuilt into heap order.
func (fb *fnBuilder) collectKindFix(ann syntax.Type, init syntax.Expr, val Operand) Operand {
	pt, ok := ann.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 || !containsInfer(ann) {
		return val
	}
	mc, ok := unwrapParens(init).(*syntax.MethodCallExpr)
	if !ok || mc.Method != "collect" || len(mc.Args) != 0 || mc.Turbo != nil {
		return val
	}
	if t := val.Type(); t == nil || t.Kind != TyVec || t.Heap || t.Deque {
		return val
	}
	switch pt.Path.Segments[len(pt.Path.Segments)-1].Name {
	case "BinaryHeap":
		return fb.heapRebuild(fb.retypeVecKind(val, false, true))
	case "VecDeque":
		return fb.retypeVec(val, true)
	}
	return val
}
