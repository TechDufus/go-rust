package interp

import "github.com/TechDufus/go-rust/syntax"

// TypeIDLtSig is the lifetime-structure part of std::any::TypeId for the
// fn-pointer / trait-object type t written in mod: its canonical rendering
// (higher-rank binders by De Bruijn index, free lifetimes erased) when that
// differs from the rendering with every lifetime elided, else "". Types
// whose lifetimes are all elided or alpha-equal to elided ones share the
// plain TypeId a backend derives from the type's shape alone.
func (p *CheckedProgram) TypeIDLtSig(t syntax.Type, mod *Module) (sig string) {
	defer func() {
		if r := recover(); r != nil {
			sig = ""
		}
	}()
	p.quiet(func() {
		ty := p.in.resolveTyIn(t, mod, nil, nil)
		if ty == nil {
			return
		}
		var c tidCanon
		full := c.render(ty, nil, false)
		var c2 tidCanon
		plain := c2.render(stripLifetimes(ty, 0), nil, false)
		if full != plain {
			sig = full
		}
	})
	return sig
}

func stripLifetimes(t *Ty, depth int) *Ty {
	if t == nil || depth > 64 {
		return t
	}
	cp := *t
	cp.Lifetimes = nil
	cp.ForLifetimes = nil
	if len(t.Args) > 0 {
		cp.Args = make([]*Ty, len(t.Args))
		for i, a := range t.Args {
			cp.Args[i] = stripLifetimes(a, depth+1)
		}
	}
	if len(t.TraitArgs) > 0 {
		cp.TraitArgs = make([]*Ty, len(t.TraitArgs))
		for i, a := range t.TraitArgs {
			cp.TraitArgs[i] = stripLifetimes(a, depth+1)
		}
	}
	if len(t.Assoc) > 0 {
		cp.Assoc = make(map[string]*Ty, len(t.Assoc))
		for k, a := range t.Assoc {
			cp.Assoc[k] = stripLifetimes(a, depth+1)
		}
	}
	return &cp
}
