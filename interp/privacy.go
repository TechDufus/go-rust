package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// checkPathPrivacy reports E0603 when a multi-segment path, resolved from
// module from, reaches through a module a name that module declares or
// imports without `pub`, from outside that module's tree. ns is the
// namespace of the last segment (-1: any, for `use` and patterns). It is
// reported at the private segment (segPos holds each segment's position;
// pos is used when unknown).
func (ck *checker) checkPathPrivacy(from *Module, segs []string, segPos []syntax.Pos, global bool, ns int, pos syntax.Pos) {
	if len(segs) > 0 && segs[0] == "" {
		segs, global = segs[1:], true
		if len(segPos) > 0 {
			segPos = segPos[1:]
		}
	}
	if len(segs) < 2 || strings.HasPrefix(segs[0], "$crate") {
		return
	}
	path := &syntax.Path{Pos: pos, Global: global}
	for i := 1; i < len(segs); i++ {
		path.Segments = append(path.Segments, syntax.PathSegment{Name: segs[i-1]})
		var ent any
		ck.quiet(func() { ent = ck.in.resolvePathIn(path, nsType, from, nil) })
		m, ok := ent.(*Module)
		if !ok {
			return
		}
		segNS := nsType
		if i == len(segs)-1 {
			segNS = ns
		}
		name := segs[i]
		if m.isPrivate(name, segNS) && !from.within(m) {
			at := pos
			if i < len(segPos) && segPos[i].Line > 0 {
				at = segPos[i]
			}
			ck.errorf(at, "E0603", "%s `%s` is private", privateKind(m, name, segNS), name)
			return
		}
	}
}

// pathSegPos returns the positions of the segments of a path.
func pathSegPos(p *syntax.Path) []syntax.Pos {
	out := make([]syntax.Pos, len(p.Segments))
	for i, s := range p.Segments {
		out[i] = s.Pos
	}
	return out
}

// pathSegNames returns the segment names of a path.
func pathSegNames(p *syntax.Path) []string {
	out := make([]string, len(p.Segments))
	for i, s := range p.Segments {
		out[i] = s.Name
	}
	return out
}

// privateKind describes the private item for E0603's message, as rustc
// does ("struct", "function", "module import", ...).
func privateKind(m *Module, name string, ns int) string {
	var ent any
	if ns == nsValue {
		ent = m.Values[name]
	} else if t, ok := m.Types[name]; ok {
		ent = t
	} else {
		ent = m.Values[name]
	}
	suffix := ""
	if ir, ok := ent.(*importRef); ok {
		suffix = " import"
		ent = ir.resolved
	}
	kind := "item"
	switch d := ent.(type) {
	case *FnDef:
		kind = "function"
	case *TypeDef:
		kind = kindWord(d)
	case *TraitDef:
		kind = "trait"
	case *ConstDef:
		kind = "constant"
		if d.Static {
			kind = "static"
		}
	case *Module:
		kind = "module"
	case *TypeAlias:
		kind = "type alias"
	}
	return kind + suffix
}
