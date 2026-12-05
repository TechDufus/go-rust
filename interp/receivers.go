package interp

import "github.com/TechDufus/go-rust/syntax"

// consumesSelf reports whether calling method on a receiver of type recv
// (not a reference: autoref never moves) certainly takes `self` by value:
// a method of the user type's impls, of the bound traits of a type
// parameter, or of the std types whose signatures gorust lists
// (std_sigs.rs), plus `into_iter` on owning collections. Unknown or
// ambiguous methods are not judged.
func (ck *checker) consumesSelf(recv *Ty, method string) bool {
	if recv == nil {
		return false
	}
	if recv.K == TyParam {
		return ck.paramMethodBySelf(recv.Name, method)
	}
	if !recv.known() {
		return false
	}
	d := recv.Def
	switch {
	case d.Mod != nil && d.Mod.Crate == ck.in.g.main && (d.Kind == TDStruct || d.Kind == TDEnum || d.Kind == TDUnion):
		return implsMethodBySelf(d.Impls, method)
	case method == "into_iter" && (d == vecDef || d.Kind == TDNative && collectionNames[d.Name]):
		return true
	}
	key := ""
	switch {
	case d == optionDef:
		key = "Option"
	case d == resultDef:
		key = "Result"
	case d.Kind == TDNative && nativeDefs[d.Name] == d:
		key = d.Name
	default:
		return false
	}
	cands := stdSigs()[key+"::"+method]
	if len(cands) == 0 {
		return false
	}
	for _, c := range cands {
		if !bySelf(c.fn.Sig.SelfParam) {
			return false
		}
	}
	return true
}

// collectionNames are the std collections whose into_iter consumes them.
var collectionNames = map[string]bool{
	"HashMap": true, "HashSet": true, "BTreeMap": true, "BTreeSet": true,
	"VecDeque": true, "BinaryHeap": true, "LinkedList": true,
}

// bySelf reports whether a receiver is `self` (or `mut self`, `self: Self`).
func bySelf(sp *syntax.SelfParam) bool {
	if sp == nil || sp.Ref {
		return false
	}
	if sp.Type == nil {
		return true
	}
	pt, ok := sp.Type.(*syntax.PathType)
	return ok && pt.Path != nil && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "Self"
}

// implsMethodBySelf reports whether the method of that name among impls
// takes self by value: inherent methods take priority; otherwise every
// trait impl providing it must agree.
func implsMethodBySelf(impls []*Impl, method string) bool {
	var found []*FnDef
	for _, im := range impls {
		if f, ok := im.Fns[method]; ok && im.Trait == nil {
			return bySelf(f.Item.Sig.SelfParam)
		}
	}
	for _, im := range impls {
		if f, ok := im.Fns[method]; ok {
			found = append(found, f)
		}
	}
	if len(found) == 0 {
		return false
	}
	for _, f := range found {
		if !bySelf(f.Item.Sig.SelfParam) {
			return false
		}
	}
	return true
}

// paramMethodBySelf reports whether method, looked up in the bound traits
// of type parameter name (and their supertraits), takes self by value.
func (ck *checker) paramMethodBySelf(name, method string) bool {
	var found []*syntax.FnItem
	for _, g := range ck.genericDecls {
		for _, b := range paramBounds(g, name) {
			if b.Trait == nil || b.Maybe {
				continue
			}
			var tr *TraitDef
			ck.quiet(func() { tr, _ = ck.in.resolvePathIn(b.Trait, nsType, ck.mod, nil).(*TraitDef) })
			if tr == nil {
				return false
			}
			for _, t := range append([]*TraitDef{tr}, ck.in.supertraits(tr)...) {
				if t.Item == nil {
					continue
				}
				for _, it := range t.Item.Items {
					if fn, ok := it.(*syntax.FnItem); ok && fn.Name == method {
						found = append(found, fn)
					}
				}
			}
		}
	}
	if len(found) == 0 {
		return false
	}
	for _, fn := range found {
		if !bySelf(fn.Sig.SelfParam) {
			return false
		}
	}
	return true
}
