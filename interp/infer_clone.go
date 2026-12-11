package interp

import "github.com/TechDufus/go-rust/syntax"

// cloneResult types `x.clone()` for a receiver of type t the way method
// probing does: at each autoderef step a shared reference `&S` clones S
// when S is Clone (shared references always are: `&&V` gives `&V`), a
// `&mut` steps through to its referent, and an owned value clones itself
// when std certainly implements Clone for it. Otherwise nil.
func cloneResult(t *term) *term {
	for range 8 {
		t = find(t)
		if t.k != tRef {
			if certainlyClone(t, 0) {
				return t
			}
			return nil
		}
		s := find(t.args[0])
		if !t.mut {
			if s.k == tRef && !s.mut || certainlyClone(s, 0) {
				return s
			}
			return nil
		}
		t = s
	}
	return nil
}

// certainlyClone reports whether t is a type std certainly implements
// Clone for (String, scalars, and std containers, tuples and arrays of
// such types).
func certainlyClone(t *term, depth int) bool {
	t = find(t)
	if depth > 8 {
		return false
	}
	switch t.k {
	case tVar:
		return t.lit != litNone // an integer or float literal
	case tTuple, tArray:
	case tCon:
		d := t.def
		switch {
		case d == stringDef || d == boolDef || d == charDef || isIntDef(d) || isFloatDef(d):
			return true
		case d == vecDef || d == optionDef || d == resultDef || d == boxDef:
		case d.Kind == TDNative:
			switch d.Name {
			case "Rc", "Arc", "Weak", "Sender", "SyncSender":
				// Clone for any T (a refcount bump): `Arc<SegQueue<T>>`, `tx.clone()`.
				return true
			case "HashMap", "HashSet", "BTreeMap", "BTreeSet", "VecDeque":
			default:
				return false
			}
		case d.Derives["Clone"] && (d.Kind == TDStruct || d.Kind == TDEnum):
			// `#[derive(Clone)] struct Ty(..)`: Clone when its arguments are
			// (derive adds `T: Clone` bounds).
		default:
			return false
		}
	default:
		return false
	}
	for _, a := range t.args {
		if !certainlyClone(a, depth+1) {
			return false
		}
	}
	return true
}

// cloneBounded reports whether a bound or where clause of the function
// being inferred names Clone: `where &mut T: Clone` makes `x.clone()` on
// a `&mut T` clone the reference itself.
func (in *inferer) cloneBounded() bool {
	if in.sig == nil {
		return false
	}
	found := false
	visitSyntax(&in.sig.Generics, func(n any) bool {
		if p, ok := n.(*syntax.Path); ok && len(p.Segments) > 0 && p.Segments[len(p.Segments)-1].Name == "Clone" {
			found = true
		}
		return !found
	})
	return found
}
