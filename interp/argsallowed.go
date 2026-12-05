package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Generic arguments where none are allowed (E0109): on a module, a
// builtin type, a type parameter, `Self` (as a type or a constructor) or
// a local variable. rustc points at the first argument and names the
// kinds of arguments given ("lifetime and type arguments").

// argsNotAllowed checks the segments of path, a type path (value false)
// or a value path (value true).
func (ck *checker) argsNotAllowed(path *syntax.Path, value bool) {
	if path == nil || path.QSelf != nil || path.Global {
		return
	}
	segs := path.Segments
	for i, seg := range segs {
		if seg.Args == nil || seg.Args.Paren || len(seg.Args.Args) == 0 {
			continue
		}
		what := ""
		switch {
		case i == 0 && len(segs) == 1 && seg.Name == "Self" && ck.implSelf != nil:
			if value {
				what = "self constructor"
			} else {
				what = "self type"
			}
		case i == 0 && len(segs) == 1 && value && ck.hasVar(seg.Name):
			what = "local variable"
		case i == 0 && len(segs) == 1 && !value && ck.isGeneric(seg.Name):
			what = "type parameter `" + seg.Name + "`"
		case i == 0 && len(segs) == 1 && !value && primitiveTypeNames[seg.Name] && seg.Name != "Self" && ck.userTypeNamed(seg.Name) == nil:
			what = "builtin type `" + seg.Name + "`"
		case i < len(segs)-1:
			var ent any
			ck.quiet(func() {
				ent = ck.in.resolvePathIn(&syntax.Path{Pos: path.Pos, Segments: segs[:i+1]}, nsType, ck.mod, nil)
			})
			if _, ok := ent.(*Module); ok {
				what = "module `" + seg.Name + "`"
			}
		}
		if what == "" {
			continue
		}
		kinds, pos := argKinds(seg.Args)
		if kinds == "" || pos.Line == 0 {
			continue
		}
		ck.errorf(pos, "E0109", "%s arguments are not allowed on %s", kinds, what)
		return
	}
}

// assocNotAllowed reports E0229 for an associated item constraint
// (`Item = u8`) in the arguments of a type path that names a struct,
// enum, union or builtin type rather than a trait.
func (ck *checker) assocNotAllowed(path *syntax.Path) {
	if path == nil || path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	last := path.Segments[len(path.Segments)-1]
	if last.Args == nil || last.Args.Paren {
		return
	}
	var at syntax.Pos
	for _, a := range last.Args.Args {
		if a.AssocName != "" {
			at = a.AssocPos
			break
		}
	}
	if at.Line == 0 {
		return
	}
	var ent any
	ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, ck.mod, nil) })
	if _, ok := ent.(*TypeDef); ok {
		ck.errorf(at, "E0229", "associated item constraints are not allowed here")
	}
}

// userTypeNamed returns what a single-segment type name resolves to in
// the current scope (nil for builtin types nothing shadows).
func (ck *checker) userTypeNamed(name string) any {
	var ent any
	ck.quiet(func() { ent = ck.in.lookupName(ck.mod, name, nsType) })
	return ent
}

// argKinds names the kinds of arguments in ga ("lifetime and type"), and
// returns the position of the first; "" when ga holds an associated item
// constraint (another error) or an argument without a position.
func argKinds(ga *syntax.GenericArgs) (string, syntax.Pos) {
	var lt, ty, cn bool
	var first syntax.Pos
	for _, a := range ga.Args {
		var p syntax.Pos
		switch {
		case a.AssocName != "":
			return "", syntax.Pos{}
		case a.Lifetime != "":
			lt, p = true, a.LtPos
		case a.Type != nil:
			ty, p = true, typePos(a.Type)
			if tt, ok := a.Type.(*syntax.TupleType); ok {
				p = tt.Pos
			}
		case a.Const != nil:
			cn, p = true, startPos(a.Const)
		}
		if first.Line == 0 {
			if p.Line == 0 {
				return "", syntax.Pos{}
			}
			first = p
		}
	}
	var words []string
	if lt {
		words = append(words, "lifetime")
	}
	if cn {
		words = append(words, "const")
	}
	if ty {
		words = append(words, "type")
	}
	switch len(words) {
	case 0:
		return "", syntax.Pos{}
	case 1:
		return words[0], first
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1], first
}
