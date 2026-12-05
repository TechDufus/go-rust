package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// isThreadLocal reports a `thread_local!` invocation: its statics are per
// thread, so they need not be Sync.
func isThreadLocal(m *syntax.MacroCall) bool {
	return m != nil && m.Path != nil && len(m.Path.Segments) > 0 && m.Path.Segments[len(m.Path.Segments)-1].Name == "thread_local"
}

// Auto traits Send and Sync (E0277, "`X` cannot be sent/shared between
// threads safely"). A type implements them structurally: a user ADT when
// all its fields do (unless the crate impls the trait, or `!Trait`, for
// it), std containers when their elements do, with the std exceptions
// (Rc, raw pointers, Cell for Sync, ...). Only certain failures are
// reported: a generic parameter, a trait object, a closure or a std type
// the checker does not model makes the answer unknown.

// culprit is a component type that does not implement auto trait trait.
type culprit struct {
	t     *Ty
	trait string
}

// autoCulprit returns the component of t that certainly does not
// implement the auto trait it names (t not implementing tr because of it),
// or nil when t implements tr or the checker cannot tell.
func (ck *checker) autoCulprit(t *Ty, tr string) *culprit {
	return ck.autoCulpritIn(t, tr, 0, map[*TypeDef]bool{})
}

func (ck *checker) autoCulpritIn(t *Ty, tr string, depth int, seen map[*TypeDef]bool) *culprit {
	if !t.known() || depth > 16 {
		return nil
	}
	self := &culprit{t, tr}
	rec := func(u *Ty, trait string) *culprit { return ck.autoCulpritIn(u, trait, depth+1, seen) }
	all := func(trait string) *culprit {
		for _, a := range t.Args {
			if c := rec(a, trait); c != nil {
				return c
			}
		}
		return nil
	}
	d := t.Def
	switch d {
	case refDef:
		if tr == "Send" && !t.Mut {
			// &T is Send when T is Sync; rustc names the reference.
			if rec(t.arg(0), "Sync") != nil {
				return self
			}
			return nil
		}
		return rec(t.arg(0), tr)
	case ptrDef:
		return self
	case tupleDef, arrayDef, sliceDef, optionDef, resultDef:
		return all(tr)
	}
	switch d.Kind {
	case TDPrim:
		return nil
	case TDNative:
		if nativeDefs[d.Name] != d {
			return nil
		}
		switch d.Name {
		case "Rc": // (Weak is not judged: rc::Weak and sync::Weak share a native)
			return self
		case "Cell", "RefCell", "OnceCell":
			if tr == "Sync" {
				return self
			}
			return all(tr)
		case "Arc":
			if c := all("Send"); c != nil {
				return c
			}
			return all("Sync")
		case "Mutex":
			return all("Send")
		case "RwLock":
			if c := all("Send"); c != nil || tr == "Send" {
				return c
			}
			return all("Sync")
		case "MutexGuard", "Ref", "RefMut":
			if tr == "Send" {
				return self
			}
			return all(tr)
		case "Receiver":
			if tr == "Sync" {
				return self
			}
			return all("Send")
		case "Sender", "SyncSender":
			return all("Send")
		case "String", "Vec", "Box", "HashMap", "HashSet", "BTreeMap", "BTreeSet", "VecDeque", "BinaryHeap", "LinkedList":
			return all(tr)
		}
		return nil
	case TDStruct, TDEnum, TDUnion:
	default:
		return nil
	}
	if d.Mod == nil {
		return nil
	}
	if d.Mod.Crate == ck.in.g.std {
		if d.Name == "PhantomData" {
			return all(tr)
		}
		return nil
	}
	if d.Mod.Crate != ck.in.g.main || seen[d] {
		return nil
	}
	if impl, negative := ck.autoImpl(d, tr); impl {
		if negative {
			return self
		}
		return nil
	}
	seen[d] = true
	defer delete(seen, d)
	fields := d.Fields
	for _, v := range d.Variants {
		fields = append(fields[:len(fields):len(fields)], v.Fields...)
	}
	for i := range fields {
		if c := rec(ck.fieldTy(d, &fields[i], t.Args), tr); c != nil {
			return c
		}
	}
	return nil
}

// autoImpl reports whether the crate implements auto trait tr for d
// (`unsafe impl Send for D`, or a blanket impl), and whether that impl is
// negative (`impl !Send for D`).
func (ck *checker) autoImpl(d *TypeDef, tr string) (impl, negative bool) {
	td := ck.markerTrait(tr)
	if td == nil {
		return true, false
	}
	for _, im := range td.Impls {
		if im.SelfDef == nil {
			return true, false // generic or blanket self type
		}
		if im.SelfDef == d {
			return true, im.Item != nil && im.Item.Negative
		}
	}
	return false, false
}

// markerTrait returns std's marker trait named name (Send, Sync).
func (ck *checker) markerTrait(name string) *TraitDef {
	m := ck.in.stdModule("marker")
	if m == nil {
		return nil
	}
	td, _ := m.Types[name].(*TraitDef)
	return td
}

// implAutoSupertraits checks an impl of a trait with Send or Sync among
// its supertraits (`trait Foo: Send`): the self type must implement them.
func (ck *checker) implAutoSupertraits(it *syntax.ImplItem) {
	var td *TraitDef
	ck.quiet(func() { td, _ = ck.in.resolvePathIn(it.Trait, nsType, ck.mod, nil).(*TraitDef) })
	if td == nil || ck.isMarker(td) || it.Negative {
		return
	}
	for _, s := range ck.in.supertraits(td) {
		if ck.isMarker(s) {
			if c := ck.autoCulprit(ck.selfTy, s.Name); c != nil {
				ck.autoErr(typePos(it.SelfTy), c)
				return
			}
		}
	}
}

// isMarker reports whether tr is std's Send or Sync.
func (ck *checker) isMarker(tr *TraitDef) bool {
	return tr != nil && (tr.Name == "Send" || tr.Name == "Sync") && ck.markerTrait(tr.Name) == tr
}

// autoErr reports E0277 for culprit c at pos.
func (ck *checker) autoErr(pos syntax.Pos, c *culprit) {
	verb := "sent"
	if c.trait == "Sync" {
		verb = "shared"
	}
	ck.errorf(pos, "E0277", "`%s` cannot be %s between threads safely", diagTypeName(c.t), verb)
}

// closureCulprit returns the culprit making closure cl not implement auto
// trait tr through a captured local of the enclosing function, or nil. A
// `move` closure owns its captures (each must be tr); a non-move closure
// may capture by reference or by value, so for Send it is reported only
// when the type is neither Send nor Sync (the Sync culprit: by reference
// is the usual mode). A local used only through field paths is captured
// precisely (Rust 2021) and is not judged.
func (ck *checker) closureCulprit(cl *syntax.ClosureExpr, tr string, limit int) *culprit {
	inner := map[string]bool{}
	field := map[string]bool{}
	type ref struct {
		name string
		mark uint32
	}
	var refs []ref
	for _, p := range cl.Params {
		visitSyntax(p.Pat, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok {
				inner[ip.Name] = true
			}
			return true
		})
	}
	visitSyntax(cl.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.IdentPat:
			inner[n.Name] = true
		case *syntax.FieldExpr:
			if pe, ok := n.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				field[pe.Path.Segments[0].Name] = true
			}
		case *syntax.PathExpr:
			if p := n.Path; p != nil && len(p.Segments) == 1 && !p.Global && p.QSelf == nil && p.Segments[0].Args == nil {
				refs = append(refs, ref{p.Segments[0].Name, p.Segments[0].Mark})
			}
		case *syntax.MacroCall:
			for _, t := range n.Tokens {
				if t.Kind == syntax.Ident {
					refs = append(refs, ref{t.Text, t.Mark})
				}
			}
		}
		return true
	})
	for _, r := range refs {
		if inner[r.name] || field[r.name] {
			continue
		}
		var t *Ty
		for i := min(limit, len(ck.vars)) - 1; i >= 0; i-- {
			if v := &ck.vars[i]; v.name == r.name && v.mark == r.mark {
				t = v.ty
				break
			}
		}
		if t == nil {
			continue
		}
		switch {
		case cl.Move || tr == "Sync":
			if c := ck.autoCulprit(t, tr); c != nil {
				return c
			}
		default:
			if ck.autoCulprit(t, "Send") != nil {
				if c := ck.autoCulprit(t, "Sync"); c != nil {
					return c
				}
			}
		}
	}
	return nil
}

// closureAuto reports E0277 at pos when closure cl, whose captures see the
// first limit locals, cannot implement auto trait tr. Like rustc, a
// predicate (`Rc<i32>: Send`, literal types after their fallback: rustc
// judges captures once the body is typed) is reported once per function.
func (ck *checker) closureAuto(cl *syntax.ClosureExpr, tr string, pos syntax.Pos, limit int) {
	c := ck.closureCulprit(cl, tr, limit)
	if c == nil {
		return
	}
	key := c.trait + " " + literalFallback.Replace(rustTypeName(c.t))
	if ck.autoSeen[key] {
		return
	}
	if ck.autoSeen == nil {
		ck.autoSeen = map[string]bool{}
	}
	ck.autoSeen[key] = true
	ck.autoErr(pos, c)
}

var literalFallback = strings.NewReplacer("{integer}", "i32", "{float}", "f64")

// closureArg returns e as a closure expression (through parentheses).
func closureArg(e syntax.Expr) *syntax.ClosureExpr {
	for {
		switch x := e.(type) {
		case *syntax.ParenExpr:
			e = x.X
		case *syntax.ClosureExpr:
			return x
		default:
			return nil
		}
	}
}
