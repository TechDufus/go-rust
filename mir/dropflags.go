package mir

// Dynamic drop state of named locals.
//
// A local moved on every path through its scope is simply skipped by the
// scope's drops (movedLocals). A local moved only on some paths (a move inside
// a nested block: an `if` arm, a loop body) or declared without an
// initializer gets a runtime drop flag: a bool local that is set when the
// local is dead (moved out / not yet initialized), tested by the scope-end
// and early-exit drops. A field moved out of a struct or tuple local is
// recorded statically (partMoved): the local then drops only the other fields.

// dropFlag is the runtime "dead" flag of a named local. uninit flags start set
// (declared without initializer) and are set again after the drop; moved flags
// start clear and are cleared again after the drop, so a local rebound on the
// next loop iteration starts afresh.
type dropFlag struct {
	local  LocalID
	uninit bool
}

// moveDepth orders the nesting of the code being lowered: a move deeper than
// its local's binding may not run on every path to the local's scope end.
func (fb *fnBuilder) moveDepth() int { return len(fb.scopes) + fb.condExtra }

func (fb *fnBuilder) noteBind(id LocalID) {
	if fb.bindDepth == nil {
		fb.bindDepth = map[LocalID]int{}
	}
	fb.bindDepth[id] = fb.moveDepth()
}

// movedConditionally reports whether a move of id happening now may be skipped
// on some path from id's binding to its scope end.
func (fb *fnBuilder) movedConditionally(id LocalID) bool {
	d, ok := fb.bindDepth[id]
	return ok && fb.moveDepth() > d
}

func (fb *fnBuilder) flagFor(id LocalID, uninit bool) *dropFlag {
	if f := fb.dropFlags[id]; f != nil {
		return f
	}
	if fb.dropFlags == nil {
		fb.dropFlags = map[LocalID]*dropFlag{}
	}
	f := &dropFlag{local: fb.newLocal("", BoolTy, true), uninit: uninit}
	fb.dropFlags[id] = f
	return f
}

func (fb *fnBuilder) setFlag(f *dropFlag, v bool) {
	fb.emitAssign(Place{Local: f.local, Type: BoolTy}, Rvalue{Kind: RvUse, Left: fb.boolOp(v), Type: BoolTy})
}

// noteMovedWhole records that local id is moved out entirely.
func (fb *fnBuilder) noteMovedWhole(id LocalID) {
	if fb.movedLocals[id] {
		return
	}
	if fb.movedConditionally(id) {
		fb.setFlag(fb.flagFor(id, false), true)
		return
	}
	fb.movedLocals[id] = true
}

// fieldPath returns the field projections of p when every step is a field of
// a struct or tuple, which is what a partial move can leave behind.
func (fb *fnBuilder) fieldPath(p Place) ([]Projection, bool) {
	if len(p.Projs) == 0 {
		return nil, false
	}
	ty := fb.fn.Locals[p.Local].Type
	out := make([]Projection, len(p.Projs))
	for i, pr := range p.Projs {
		if ty == nil {
			return nil, false
		}
		out[i] = pr
		switch {
		case pr.Kind == ProjField && ty.Kind == TyStruct:
			if fb.l.structMap[ty.Name] == nil {
				return nil, false
			}
			if fn, _, _ := fb.l.lookupTraitMethod(ty, "Drop", "drop"); fn != nil {
				return nil, false
			}
		case pr.Kind == ProjField && ty.Kind == TyTuple:
		case pr.Kind == ProjIndex && ty.Kind == TyArray:
			// `arr[i]` with i a pattern's constant: element i, keyed by
			// FieldIdx like a field.
			c, ok := fb.constIndex[pr.IndexLocal]
			if !ok || c < 0 || c >= ty.Len {
				return nil, false
			}
			out[i].FieldIdx = int(c)
		default:
			return nil, false
		}
		ty = pr.Type
	}
	return out, true
}

// noteConstIndex records that index temp id holds the constant c.
func (fb *fnBuilder) noteConstIndex(id LocalID, c int64) {
	if fb.constIndex == nil {
		fb.constIndex = map[LocalID]int64{}
	}
	fb.constIndex[id] = c
}

// notePartialMove records that the field place p is moved out of its local.
// It reports false when the move cannot be tracked per field.
func (fb *fnBuilder) notePartialMove(p Place) bool {
	if fb.movedLocals[p.Local] || fb.movedConditionally(p.Local) {
		return false
	}
	path, ok := fb.fieldPath(p)
	if !ok {
		return false
	}
	if _, named := fb.bindDepth[p.Local]; !named {
		return false
	}
	for _, q := range fb.partMoved[p.Local] {
		if samePath(q, path) {
			return true
		}
	}
	if fb.partMoved == nil {
		fb.partMoved = map[LocalID][][]Projection{}
	}
	fb.partMoved[p.Local] = append(fb.partMoved[p.Local], append([]Projection(nil), path...))
	return true
}

func samePath(a, b []Projection) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Kind != b[i].Kind || a[i].FieldIdx != b[i].FieldIdx || a[i].VariantIdx != b[i].VariantIdx {
			return false
		}
	}
	return true
}

// reinitPartial forgets the partial move of field place p once it is assigned
// again, reporting whether the field was moved out (so its old value is gone).
func (fb *fnBuilder) reinitPartial(p Place) bool {
	moved := fb.partMoved[p.Local]
	if len(moved) == 0 {
		return false
	}
	path, ok := fb.fieldPath(p)
	if !ok {
		return false
	}
	for i, q := range moved {
		if samePath(q, path) {
			fb.partMoved[p.Local] = append(append([][]Projection(nil), moved[:i]...), moved[i+1:]...)
			return true
		}
	}
	return false
}

// partGroup records the fields moved out of a local on some paths only: flag
// is set where they are moved, and the local then drops all but paths. The
// paths of one enum variant share a group (variant -1: a struct or tuple).
type partGroup struct {
	flag    LocalID
	variant int
	paths   [][]Projection
}

// noteCondPartial records a conditional move of the field place p out of a
// named local: a field of a struct or tuple, or of an enum variant's payload.
// It reports false when the move cannot be tracked that way.
func (fb *fnBuilder) noteCondPartial(p Place) bool {
	if _, named := fb.bindDepth[p.Local]; !named || fb.movedLocals[p.Local] || !fb.movedConditionally(p.Local) {
		return false
	}
	if fb.dropFlags[p.Local] != nil {
		return false
	}
	ty := fb.fn.Locals[p.Local].Type
	variant := -1
	path := p.Projs
	if ty != nil && ty.Kind == TyEnum {
		if fb.l.enumMap[ty.Name] == nil || len(p.Projs) != 2 || p.Projs[0].Kind != ProjDowncast || p.Projs[1].Kind != ProjField {
			return false
		}
		if fn, _, _ := fb.l.lookupTraitMethod(ty, "Drop", "drop"); fn != nil {
			return false
		}
		variant = p.Projs[0].VariantIdx
	} else if pth, ok := fb.fieldPath(p); ok {
		path = pth
	} else {
		return false
	}
	var g *partGroup
	for _, c := range fb.partGroups[p.Local] {
		if c.variant == variant {
			g = c
		}
	}
	if g == nil {
		g = &partGroup{flag: fb.newLocal("", BoolTy, true), variant: variant}
		if fb.partGroups == nil {
			fb.partGroups = map[LocalID][]*partGroup{}
		}
		fb.partGroups[p.Local] = append(fb.partGroups[p.Local], g)
	}
	dup := false
	for _, q := range g.paths {
		dup = dup || samePath(q, path)
	}
	if !dup {
		g.paths = append(g.paths, append([]Projection(nil), path...))
	}
	fb.setFlag(&dropFlag{local: g.flag}, true)
	return true
}

// emitDropExcept drops the parts of p (a struct, tuple or enum place) that are
// not in moved, the field paths moved out of it, in declaration order.
func (fb *fnBuilder) emitDropExcept(p Place, moved [][]Projection) {
	for _, m := range moved {
		if len(m) == 0 {
			return
		}
	}
	type part struct {
		name string
		ty   *Type
	}
	var parts []part
	var lead []Projection
	switch p.Type.Kind {
	case TyStruct:
		if st := fb.l.structMap[p.Type.Name]; st != nil {
			for _, f := range st.Fields {
				parts = append(parts, part{f.Name, f.Type})
			}
		}
	case TyTuple:
		for _, et := range p.Type.Elems {
			parts = append(parts, part{"", et})
		}
	case TyArray:
		for i := int64(0); i < p.Type.Len; i++ {
			parts = append(parts, part{"", p.Type.Elem})
		}
	case TyEnum:
		if en := fb.l.enumMap[p.Type.Name]; en != nil && moved[0][0].Kind == ProjDowncast {
			vi := moved[0][0].VariantIdx
			lead = []Projection{{Kind: ProjDowncast, VariantIdx: vi, Type: p.Type}}
			for _, f := range en.Variants[vi].Fields {
				parts = append(parts, part{f.Name, f.Type})
			}
			rest := make([][]Projection, len(moved))
			for i, m := range moved {
				rest[i] = m[1:]
			}
			moved = rest
		}
	}
	for fi, pt := range parts {
		var sub [][]Projection
		for _, m := range moved {
			if m[0].FieldIdx == fi {
				sub = append(sub, m[1:])
			}
		}
		var fp Place
		if p.Type.Kind == TyArray {
			idxT := fb.newTemp(UsizeTy)
			fb.emitAssign(idxT, Rvalue{Kind: RvUse, Left: fb.intOp(int64(fi), UsizeTy), Type: UsizeTy})
			fp = Place{Local: p.Local, Projs: append(append([]Projection(nil), p.Projs...), Projection{Kind: ProjIndex, IndexLocal: idxT.Local, Type: pt.ty}), Type: pt.ty}
		} else {
			projs := append(append(append([]Projection(nil), p.Projs...), lead...), Projection{Kind: ProjField, FieldIdx: fi, FieldName: pt.name, Type: pt.ty})
			fp = Place{Local: p.Local, Projs: projs, Type: pt.ty}
		}
		if len(sub) == 0 {
			fb.emitDropPlace(fp)
		} else {
			fb.emitDropExcept(fp, sub)
		}
	}
}

// emitDropGroups drops id after conditional partial moves: all but the fields
// of the group whose flag is set, else the whole value.
func (fb *fnBuilder) emitDropGroups(id LocalID, groups []*partGroup) {
	ty := fb.fn.Locals[id].Type
	whole := Place{Local: id, Type: ty}
	join := fb.newBlock()
	for _, g := range groups {
		dropBB, nextBB := fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{
			Kind:      TermSwitchInt,
			Discr:     Operand{Kind: OpCopy, Place: Place{Local: g.flag, Type: BoolTy}},
			Targets:   []SwitchTarget{{Value: 1, Target: dropBB}},
			Otherwise: nextBB,
		})
		fb.cur = dropBB
		fb.emitDropExcept(whole, g.paths)
		fb.terminate(Terminator{Kind: TermGoto, Target: join})
		fb.cur = nextBB
	}
	fb.emitDropPlace(whole)
	fb.terminate(Terminator{Kind: TermGoto, Target: join})
	fb.cur = join
	for _, g := range groups {
		fb.setFlag(&dropFlag{local: g.flag}, false)
	}
}

// emitDropLocalFlagged runs body (the drop of id) unless id's runtime flag
// says it is dead.
func (fb *fnBuilder) emitDropLocalFlagged(f *dropFlag, body func()) {
	if fb.termSet(fb.cur) {
		return
	}
	dropBB, joinBB := fb.newBlock(), fb.newBlock()
	fb.terminate(Terminator{
		Kind:      TermSwitchInt,
		Discr:     Operand{Kind: OpCopy, Place: Place{Local: f.local, Type: BoolTy}},
		Targets:   []SwitchTarget{{Value: 1, Target: joinBB}},
		Otherwise: dropBB,
	})
	fb.cur = dropBB
	body()
	if !fb.termSet(fb.cur) {
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
	}
	fb.cur = joinBB
	fb.setFlag(f, f.uninit)
}
