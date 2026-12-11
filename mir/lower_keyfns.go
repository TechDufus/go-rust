package mir

import (
	"github.com/TechDufus/go-rust/syntax"
)

// Key functions for HashMap / HashSet / BTreeMap / BTreeSet.
//
// The C runtime stores maps and sets as insertion-ordered arrays with an
// open-addressing index. It hashes, compares and orders integer, string and
// other plain keys itself. A key type whose Hash, PartialEq or Ord a program
// writes by hand needs those impls called instead, so for each such key type
// the lowerer synthesizes
//
//	gr_keyhash_<K>(&K) -> u64   the key's `Hash` through std's DefaultHasher
//	gr_keyeq_<K>(&K, &K) -> bool  `==` (a user PartialEq)
//	gr_keycmp_<K>(&K, &K) -> i32  -1 / 0 / 1 from the user's Ord / PartialOrd
//
// and the C backend calls them by name when they exist.

func isPlainHashKey(t *Type) bool {
	return t.IsInt() || t.Kind == TyBool || t.Kind == TyChar || t.Kind == TyStr || t.Kind == TyString
}

// keyHasManualImpl reports whether t, or a type it contains by value or
// through a pointer, is a struct / enum with a hand-written impl of
// trait.method (a derived impl has no body to find).
func (l *lowerer) keyHasManualImpl(t *Type, trait, method string, seen map[string]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TyRef, TyBox, TyRc, TyArray, TySlice, TyVec, TyOption:
		return l.keyHasManualImpl(t.Elem, trait, method, seen)
	case TyResult:
		return l.keyHasManualImpl(t.Ok, trait, method, seen) || l.keyHasManualImpl(t.Err, trait, method, seen)
	case TyTuple:
		for _, el := range t.Elems {
			if l.keyHasManualImpl(el, trait, method, seen) {
				return true
			}
		}
	case TyStruct, TyEnum:
		if seen[t.Name] {
			return false
		}
		seen[t.Name] = true
		if fn, _, _ := l.lookupTraitMethod(t, trait, method); fn != nil && fn.Item != nil && fn.Item.Body != nil {
			return true
		}
		if t.Kind == TyStruct {
			if sd := l.structMap[t.Name]; sd != nil {
				for _, f := range sd.Fields {
					if l.keyHasManualImpl(f.Type, trait, method, seen) {
						return true
					}
				}
			}
		} else if en := l.enumMap[t.Name]; en != nil {
			for _, v := range en.Variants {
				for _, f := range v.Fields {
					if l.keyHasManualImpl(f.Type, trait, method, seen) {
						return true
					}
				}
			}
		}
	}
	return false
}

// keyFnFunc starts the synthetic function name(a: &K, b: &K) -> ret (b only
// when two is set), registered in fnMap first.
func (l *lowerer) keyFnFunc(name string, key, ret *Type, two bool) (*Function, *fnBuilder) {
	ptrTy := &Type{Kind: TyRef, Elem: key}
	mfn := &Function{
		Name:    name,
		Rust:    name,
		RetType: ret,
		Locals: []Local{
			{ID: 0, Name: "_ret", Type: ret, Mut: true},
			{ID: 1, Name: "_a", Type: ptrTy},
		},
		Params: []LocalID{1},
	}
	if two {
		mfn.Locals = append(mfn.Locals, Local{ID: 2, Name: "_b", Type: ptrTy})
		mfn.Params = append(mfn.Params, 2)
	}
	l.fnMap[name] = mfn
	fb := &fnBuilder{
		l:           l,
		fn:          mfn,
		mod:         l.cp.Crate.Root,
		terminated:  map[BlockID]bool{},
		movedLocals: map[LocalID]bool{},
	}
	fb.cur = fb.newBlock()
	return mfn, fb
}

// finishKeyFn stores res as the return value, returns, and registers the
// function; on a lowering error it unregisters it and reports false.
func (l *lowerer) finishKeyFn(mfn *Function, fb *fnBuilder, res Operand) bool {
	if fb.err != nil {
		delete(l.fnMap, mfn.Name)
		return false
	}
	if !fb.termSet(fb.cur) {
		fb.emitAssign(Place{Local: 0, Type: mfn.RetType}, Rvalue{Kind: RvUse, Left: res, Type: mfn.RetType})
		fb.terminate(Terminator{Kind: TermReturn})
	}
	l.prog.Functions = append(l.prog.Functions, mfn)
	return true
}

func (l *lowerer) ensureKeyHashFn(key *Type) bool {
	name := "gr_keyhash_" + key.Mangle()
	if _, ok := l.fnMap[name]; ok {
		return false
	}
	if isPlainHashKey(key) {
		return false
	}
	hname, err := l.ensureHashFn(key, HasherTy)
	if err != nil {
		// No native Hash: the C side keeps every such key in one chain.
		return false
	}
	mfn, fb := l.keyFnFunc(name, key, U64Ty, false)
	h := fb.newTemp(HasherTy)
	fb.emitAssign(h, Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_new", Type: HasherTy})
	next := fb.newBlock()
	fb.terminate(Terminator{
		Kind:   TermCall,
		Callee: hname,
		Args:   []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: mfn.Locals[1].Type}}, {Kind: OpCopy, Place: fb.refOfPlace(h, true)}},
		Dest:   &Place{Local: fb.newTemp(UnitTy).Local, Type: UnitTy},
		Next:   next,
	})
	fb.cur = next
	res := fb.newTemp(U64Ty)
	fb.emitAssign(res, Rvalue{Kind: RvIntrinsic, Intrinsic: "hasher_finish", Elems: []Operand{{Kind: OpCopy, Place: fb.refOfPlace(h, false)}}, Type: U64Ty})
	return l.finishKeyFn(mfn, fb, Operand{Kind: OpCopy, Place: res})
}

func (l *lowerer) ensureKeyEqFn(key *Type) bool {
	name := "gr_keyeq_" + key.Mangle()
	if _, ok := l.fnMap[name]; ok {
		return false
	}
	if isPlainHashKey(key) || !l.keyHasManualImpl(key, "PartialEq", "eq", map[string]bool{}) {
		return false
	}
	mfn, fb := l.keyFnFunc(name, key, BoolTy, true)
	pt := mfn.Locals[1].Type
	res := fb.lowerTemplate(`{ *__a == *__b }`, []tmplBind{
		{"__a", Operand{Kind: OpCopy, Place: Place{Local: 1, Type: pt}}},
		{"__b", Operand{Kind: OpCopy, Place: Place{Local: 2, Type: pt}}},
	}, nil, BoolTy, syntax.Pos{})
	return l.finishKeyFn(mfn, fb, res)
}

// setKeyCmpBody orders two sets (BTreeSet as a key) the way std does:
// lexicographically over their elements in order.
const setKeyCmpBody = `{
let __x = __a.iter().collect::<Vec<_>>();
let __y = __b.iter().collect::<Vec<_>>();
let mut __i = 0usize;
let mut __r = 0i32;
while __i < __x.len() && __i < __y.len() && __r == 0 {
    if *__x[__i] < *__y[__i] { __r = -1i32; } else if *__x[__i] > *__y[__i] { __r = 1i32; }
    __i += 1;
}
if __r != 0 { __r } else if __x.len() < __y.len() { -1i32 } else if __x.len() > __y.len() { 1i32 } else { 0i32 }
}`

func (l *lowerer) ensureKeyCmpFn(key *Type) bool {
	name := "gr_keycmp_" + key.Mangle()
	if _, ok := l.fnMap[name]; ok {
		return false
	}
	if key.Kind == TyHashSet {
		mfn, fb := l.keyFnFunc(name, key, I32Ty, true)
		pt := mfn.Locals[1].Type
		res := fb.lowerTemplate(setKeyCmpBody, []tmplBind{
			{"__a", Operand{Kind: OpCopy, Place: Place{Local: 1, Type: pt}}},
			{"__b", Operand{Kind: OpCopy, Place: Place{Local: 2, Type: pt}}},
		}, nil, I32Ty, syntax.Pos{})
		return l.finishKeyFn(mfn, fb, res)
	}
	if isPlainHashKey(key) || !(l.keyHasManualImpl(key, "Ord", "cmp", map[string]bool{}) || l.keyHasManualImpl(key, "PartialOrd", "partial_cmp", map[string]bool{})) {
		return false
	}
	mfn, fb := l.keyFnFunc(name, key, I32Ty, true)
	pt := mfn.Locals[1].Type
	body := `{ if *__a < *__b { -1i32 } else if *__a > *__b { 1i32 } else { 0i32 } }`
	if key.Kind == TyStruct || key.Kind == TyEnum {
		if fn, _, _ := l.lookupTraitMethod(key, "Ord", "cmp"); fn != nil && fn.Item != nil && fn.Item.Body != nil {
			body = `{ match (*__a).cmp(&*__b) { std::cmp::Ordering::Less => -1i32, std::cmp::Ordering::Equal => 0i32, std::cmp::Ordering::Greater => 1i32 } }`
		}
	}
	res := fb.lowerTemplate(body, []tmplBind{
		{"__a", Operand{Kind: OpCopy, Place: Place{Local: 1, Type: pt}}},
		{"__b", Operand{Kind: OpCopy, Place: Place{Local: 2, Type: pt}}},
	}, nil, I32Ty, syntax.Pos{})
	return l.finishKeyFn(mfn, fb, res)
}

// fillKeyFns synthesizes the key functions of every map / set type the
// program mentions; it reports whether it created any (the caller drains
// the queue and calls it again, as for fillUpcasts).
func (l *lowerer) fillKeyFns() bool {
	changed := false
	seen := map[string]bool{}
	var visit func(t *Type)
	visit = func(t *Type) {
		if t == nil {
			return
		}
		switch t.Kind {
		case TyHashMap, TyHashSet:
			key := t.Key
			if t.Kind == TyHashSet {
				key = t.Elem
			}
			if key != nil {
				id := key.Mangle()
				if !seen[id] {
					seen[id] = true
					if l.ensureKeyHashFn(key) {
						changed = true
					}
					if l.ensureKeyEqFn(key) {
						changed = true
					}
					if l.ensureKeyCmpFn(key) {
						changed = true
					}
				}
			}
			visit(t.Key)
			visit(t.Val)
			visit(t.Elem)
			return
		case TyStruct, TyEnum:
			return
		}
		visit(t.Elem)
		visit(t.Key)
		visit(t.Val)
		visit(t.Ok)
		visit(t.Err)
		for _, el := range t.Elems {
			visit(el)
		}
	}
	for i := 0; i < len(l.prog.Functions); i++ {
		for _, loc := range l.prog.Functions[i].Locals {
			visit(loc.Type)
		}
	}
	for _, sd := range l.prog.Structs {
		for _, f := range sd.Fields {
			visit(f.Type)
		}
	}
	for _, en := range l.prog.Enums {
		for _, v := range en.Variants {
			for _, f := range v.Fields {
				visit(f.Type)
			}
		}
	}
	return changed
}

// typeNeedsDropGlue is `mem::needs_drop::<T>()`: whether dropping a T does
// anything (a user Drop impl, or owned heap data in it).
func (l *lowerer) typeNeedsDropGlue(t *Type, seen map[string]bool) bool {
	if t == nil || t.NoDrop {
		return false
	}
	switch t.Kind {
	case TyString, TyVec, TyBox, TyRc, TyWeak, TyHashMap, TyHashSet, TySender, TyReceiver, TyFile, TyMutex, TyRwLock, TyJoinHandle:
		return true
	case TyDynTrait:
		return t.DynOwned || t.DynRc
	case TyOption, TyArray, TyRefCell, TyCell, TyUnsafeCell:
		return l.typeNeedsDropGlue(t.Elem, seen)
	case TyResult:
		return l.typeNeedsDropGlue(t.Ok, seen) || l.typeNeedsDropGlue(t.Err, seen)
	case TyTuple:
		for _, el := range t.Elems {
			if l.typeNeedsDropGlue(el, seen) {
				return true
			}
		}
	case TyStruct, TyEnum:
		if seen[t.Name] {
			return false
		}
		seen[t.Name] = true
		if l.needsDrop(t) {
			return true
		}
		if t.Kind == TyStruct {
			if sd := l.structMap[t.Name]; sd != nil {
				for _, f := range sd.Fields {
					if l.typeNeedsDropGlue(f.Type, seen) {
						return true
					}
				}
			}
		} else if en := l.enumMap[t.Name]; en != nil {
			for _, v := range en.Variants {
				for _, f := range v.Fields {
					if l.typeNeedsDropGlue(f.Type, seen) {
						return true
					}
				}
			}
		}
	}
	return false
}
