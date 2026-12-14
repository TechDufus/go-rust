package mir

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// ClosureInfo records the generated environment struct and call function of a capturing closure.
type ClosureInfo struct {
	EnvName string
	CallFn  string
	Params  []*Type
	Ret     *Type
}

// ensureDynTrait builds or retrieves a DynTraitDef for `dyn Trait` / `dyn Fn(A) -> R`.
func (l *lowerer) ensureDynTrait(dt *syntax.DynTraitType, mod *interp.Module, selfTy *Type, tyArgs map[string]*Type) *Type {
	if dt == nil || len(dt.Bounds) == 0 {
		return &Type{Kind: TyDynTrait, Name: "gr_dyn_Any"}
	}
	// Pick the primary non-auto trait bound (skip Send/Sync/'static).
	var primary *syntax.Path
	for _, b := range dt.Bounds {
		if b.Trait == nil || len(b.Trait.Segments) == 0 {
			continue
		}
		nm := b.Trait.Segments[len(b.Trait.Segments)-1].Name
		if primary == nil {
			primary = b.Trait
		}
		if nm != "Send" && nm != "Sync" && nm != "Unpin" && nm != "Sized" {
			primary = b.Trait
			break
		}
	}
	if primary == nil {
		return l.ensureEmptyDynTrait("Any")
	}
	last := primary.Segments[len(primary.Segments)-1]
	tname := last.Name

	// Special case: `dyn Fn(...) -> R`, `dyn FnMut(...) -> R`, `dyn FnOnce(...) -> R`
	if tname == "Fn" || tname == "FnMut" || tname == "FnOnce" {
		var params []*Type
		ret := UnitTy
		if last.Args != nil && last.Args.Paren {
			for _, pt := range last.Args.Inputs {
				params = append(params, l.resolveType(pt, mod, selfTy, tyArgs))
			}
			if last.Args.Output != nil {
				ret = l.resolveType(last.Args.Output, mod, selfTy, tyArgs)
			}
		}
		var mb strings.Builder
		mb.WriteString("gr_dyn_Fn")
		for _, pt := range params {
			mb.WriteString("__")
			mb.WriteString(pt.Mangle())
		}
		mb.WriteString("_r_")
		mb.WriteString(ret.Mangle())
		dynName := mb.String()
		if _, exists := l.dynMap[dynName]; !exists {
			def := &DynTraitDef{
				Name:  dynName,
				Trait: "Fn",
				Methods: []DynMethodSig{
					{Name: "call", Params: params, Ret: ret},
				},
			}
			l.dynMap[dynName] = def
			l.prog.DynTraits = append(l.prog.DynTraits, def)
		}
		return &Type{Kind: TyDynTrait, Name: dynName, Elems: params, Ret: ret, FnOnce: tname == "FnOnce"}
	}

	// Resolve TraitDef in type namespace.
	var tr *interp.TraitDef
	if ent := l.cp.ResolveType(primary, mod); ent != nil {
		if td, ok := ent.(*interp.TraitDef); ok {
			tr = td
		}
	}
	// Resolve trait generic arguments & associated type bindings (`dyn MyTrait<i32>`, `dyn Foo<A = Bar>`).
	sub := map[string]*Type{}
	var traitArgs []*Type
	var gsuffix strings.Builder
	if last.Args != nil && tr != nil {
		gi := 0
		for _, a := range last.Args.Args {
			if a.AssocName != "" && a.Type != nil {
				ct := l.resolveType(a.Type, mod, selfTy, tyArgs)
				sub["Self::"+a.AssocName] = ct
				gsuffix.WriteString("__eq_")
				gsuffix.WriteString(sanitizeIdent(a.AssocName))
				gsuffix.WriteString("_")
				gsuffix.WriteString(ct.Mangle())
			} else if a.Type != nil {
				ct := l.resolveType(a.Type, mod, selfTy, tyArgs)
				if gi < len(tr.Params) {
					sub[tr.Params[gi]] = ct
				}
				traitArgs = append(traitArgs, ct)
				gsuffix.WriteString("__")
				gsuffix.WriteString(ct.Mangle())
				gi++
			}
		}
	}
	keyPath := tname
	if tr != nil && tr.Path != "" {
		keyPath = tr.Path
		// Two dependency crates may each declare `util::prefilter::PrefilterI`
		// (aho-corasick and regex-automata): qualify by crate, as type names are.
		if c := tr.Mod; c != nil && c.Crate != nil && c.Crate != l.cp.Std && c.Crate.Name != "" && c.Crate.Name != "main" {
			keyPath = c.Crate.Name + "__" + keyPath
		}
	}
	dynName := "gr_dyn_" + sanitizeIdent(keyPath) + gsuffix.String()
	if _, exists := l.dynMap[dynName]; !exists {
		def := &DynTraitDef{
			Name:      dynName,
			Trait:     tname,
			TraitArgs: traitArgs,
		}
		for k, v := range sub {
			if an, ok := strings.CutPrefix(k, "Self::"); ok {
				if def.Assoc == nil {
					def.Assoc = map[string]*Type{}
				}
				def.Assoc[an] = v
			}
		}
		// Register early before resolving method signatures so recursive traits
		// like `Error::source(&self) -> Option<&(dyn Error + 'static)>` terminate cleanly!
		l.dynMap[dynName] = def
		if tr != nil {
			if l.dynTraitOf == nil {
				l.dynTraitOf = map[string]*interp.TraitDef{}
			}
			l.dynTraitOf[dynName] = tr
		}
		l.prog.DynTraits = append(l.prog.DynTraits, def)
		if tr != nil {
			// Collect object-safe methods from trait + supertraits in deterministic order.
			seenM := map[string]bool{}
			var collectTraitMethods func(cur *interp.TraitDef)
			collectTraitMethods = func(cur *interp.TraitDef) {
				if cur == nil {
					return
				}
				var names []string
				for mn := range cur.Fns {
					names = append(names, mn)
				}
				sort.Strings(names)
				for _, mn := range names {
					// Debug::fmt and Display::fmt both name `fmt`: Debug's
					// slot is `fmt_debug` so `{:?}` through dyn stays distinct.
					sn := mn
					if mn == "fmt" && cur.Name == "Debug" {
						sn = "fmt_debug"
					}
					if seenM[sn] {
						continue
					}
					fn := cur.Fns[mn]
					if fn.Item == nil || fn.Item.Sig.SelfParam == nil {
						continue
					}
					// Skip generic methods (not object-safe)
					hasTyParam := false
					for _, gp := range fn.Item.Sig.Generics.Params {
						if gp.Kind == syntax.TypeParam {
							hasTyParam = true
							break
						}
					}
					if hasTyParam || selfSizedWhere(fn.Item.Sig.Generics) {
						continue
					}
					seenM[sn] = true
					var ps []*Type
					for _, p := range fn.Item.Sig.Params {
						ps = append(ps, l.resolveType(p.Type, cur.Mod, nil, sub))
					}
					ret := UnitTy
					if fn.Item.Sig.Ret != nil {
						ret = l.resolveType(fn.Item.Sig.Ret, cur.Mod, nil, sub)
					}
					sp := fn.Item.Sig.SelfParam
					def.Methods = append(def.Methods, DynMethodSig{Name: sn, Params: ps, Ret: ret, Consumes: !sp.Ref && sp.Type != nil && isBoxSelfAST(sp.Type)})
				}
				if cur.Item != nil {
					for _, b := range cur.Item.Supertraits {
						if b.Trait == nil || len(b.Trait.Segments) == 0 {
							continue
						}
						bLast := b.Trait.Segments[len(b.Trait.Segments)-1]
						if bLast.Args != nil {
							for _, a := range bLast.Args.Args {
								if a.AssocName != "" && a.Type != nil && sub["Self::"+a.AssocName] == nil {
									sub["Self::"+a.AssocName] = l.resolveType(a.Type, cur.Mod, nil, sub)
								}
							}
							// `trait Foo: PartialEq<i32>`: the supertrait's own
							// parameters (Rhs) take the written arguments.
							if st, ok := l.cp.ResolveType(b.Trait, cur.Mod).(*interp.TraitDef); ok && st.Item != nil {
								var pos []syntax.Type
								for _, a := range bLast.Args.Args {
									if a.AssocName == "" && a.Type != nil {
										pos = append(pos, a.Type)
									}
								}
								i := 0
								for _, gp := range st.Item.Generics.Params {
									if gp.Kind != syntax.TypeParam {
										continue
									}
									if i < len(pos) {
										sub[gp.Name] = l.resolveType(pos[i], cur.Mod, nil, sub)
									}
									i++
								}
							}
						}
					}
				}
				for _, sup := range l.cp.Supertraits(cur) {
					collectTraitMethods(sup)
				}
			}
			collectTraitMethods(tr)
			// std's io::Write is an empty marker in the prelude (its impls are
			// native); its object-safe methods are listed here so `dyn
			// io::Write` has slots.
			if len(tr.Fns) == 0 && tr.Name == "Write" && tr.Mod != nil && tr.Mod.Crate != nil && tr.Mod.Crate == l.cp.Std && tr.Mod.Name == "io" {
				byteSl := &Type{Kind: TySlice, Elem: U8Ty}
				res := func(ok *Type) *Type { return &Type{Kind: TyResult, Ok: ok, Err: l.ioErrTy()} }
				def.Methods = append(def.Methods,
					DynMethodSig{Name: "flush", Ret: res(UnitTy)},
					DynMethodSig{Name: "write", Params: []*Type{byteSl}, Ret: res(UsizeTy)},
					DynMethodSig{Name: "write_all", Params: []*Type{byteSl}, Ret: res(UnitTy)},
				)
			}
		}
	}
	return &Type{Kind: TyDynTrait, Name: dynName}
}

func (l *lowerer) ensureEmptyDynTrait(traitName string) *Type {
	dynName := "gr_dyn_" + sanitizeIdent(traitName)
	if _, exists := l.dynMap[dynName]; !exists {
		def := &DynTraitDef{Name: dynName, Trait: traitName}
		l.dynMap[dynName] = def
		l.prog.DynTraits = append(l.prog.DynTraits, def)
	}
	return &Type{Kind: TyDynTrait, Name: dynName}
}

// ensureVTable builds or retrieves the concrete VTableDef pairing `dynTy` with `implTy`.
func (l *lowerer) ensureVTable(dynTy *Type, implTy *Type) *VTableDef {
	def := l.dynMap[dynTy.Name]
	if def == nil {
		def = &DynTraitDef{Name: dynTy.Name, Trait: dynTy.Name}
		l.dynMap[dynTy.Name] = def
		l.prog.DynTraits = append(l.prog.DynTraits, def)
	}
	vtName := "gr_vt_" + sanitizeIdent(dynTy.Name) + "__for__" + implTy.Mangle()
	if vt, exists := l.vtMap[vtName]; exists {
		return vt
	}
	vt := &VTableDef{
		Name:     vtName,
		DynName:  dynTy.Name,
		ImplType: implTy,
		Methods:  make([]string, len(def.Methods)),
		ByVal:    make([]bool, len(def.Methods)),
	}
	vt.TypeID = typeIDOf(implTy)
	if sz, al, ok := l.rustSizeAlign(implTy); ok {
		vt.RustSize, vt.RustAlign, vt.HasRustLayout = sz, al, true
	}
	if l.needsDrop(implTy) {
		vt.DropFn = l.ensureDropGlue(implTy)
	}
	// Register early to break recursion.
	l.vtMap[vtName] = vt
	l.prog.VTables = append(l.prog.VTables, vt)

	if def.Trait == "Fn" && len(def.Methods) == 1 && def.Methods[0].Name == "call" {
		if implTy.Kind == TyFnPtr {
			vt.IsFnPtr = true
			return vt
		}
		if implTy.Kind == TyStruct {
			if ci, ok := l.closureTypes[implTy.Name]; ok {
				vt.Methods[0] = ci.CallFn
				return vt
			}
		}
	}

	for i, m := range def.Methods {
		var fn *interp.FnDef
		var st *Type
		var sub map[string]*Type
		isFmt := m.Name == "fmt" || m.Name == "fmt_debug"
		if isFmt && implTy.Kind != TyStruct && implTy.Kind != TyEnum {
			// Built-in types (String, str, numbers) format natively in the
			// emitter's shim; prelude impls on their stand-ins (fmt::Error is
			// a String here) do not apply.
			continue
		}
		switch m.Name {
		case "fmt_debug":
			fn, st, sub = l.lookupTraitMethod(implTy, "Debug", "fmt")
		case "fmt":
			fn, st, sub = l.lookupTraitMethod(implTy, "Display", "fmt")
		case "eq", "ne":
			// A PartialEq supertrait (`trait Shape: PartialEq<u32>`): the
			// impl whose Rhs is the slot's `&Rhs` parameter.
			if len(m.Params) == 1 && m.Params[0] != nil && m.Params[0].Kind == TyRef && m.Params[0].Elem != nil {
				fn, st, sub = l.lookupTraitMethodWithTraitArgs(implTy, "PartialEq", m.Name, []*Type{m.Params[0].Elem})
			}
		}
		if fn == nil && m.Name != "fmt_debug" && len(def.TraitArgs) > 0 {
			fn, st, sub = l.lookupTraitMethodWithTraitArgs(implTy, def.Trait, m.Name, def.TraitArgs)
		}
		if fn == nil && m.Name != "fmt_debug" {
			fn, st, sub = l.lookupTraitMethod(implTy, def.Trait, m.Name)
		}
		if fn == nil && m.Name != "fmt_debug" {
			fn, st, sub = l.lookupMethod(implTy, m.Name)
		}
		if fn == nil && m.Name == "fmt" {
			if f := l.stdErrorFmtFn(implTy); f != "" {
				vt.Methods[i] = f
				continue
			}
		}
		if fn != nil {
			mangled, err := l.enqueueFn(fn, st, sub)
			if err == nil {
				vt.Methods[i] = mangled
				if fn.TrackCallerImplOnly() {
					vt.Methods[i] = l.locationShim(mangled, fn)
				}
				// `self` / `self: Self` move the value out of the box; `self:
				// Box<Self>` (Rc, Pin, ..) takes the data pointer itself.
				if fn.Item != nil {
					if sp := fn.Item.Sig.SelfParam; sp != nil && !sp.Ref && (sp.Type == nil || isSelfTypeAST(sp.Type)) {
						vt.ByVal[i] = true
					}
				}
			}
		}
		// `&mut String` / `&mut Formatter` / `&mut Vec<u8>` as `&mut dyn
		// fmt::Write` / `io::Write`: their trait impls are native, so the slot
		// calls a shim lowering the method the way a direct call does. Other
		// std types (iterator views, closures) keep their own dyn paths. A
		// builtin PartialEq (`trait Foo: PartialEq<i32>` on i32) is native too,
		// as is a derived one (an `impl Eq` struct value).
		nativeEq := (m.Name == "eq" || m.Name == "ne") && len(m.Params) == 1
		if fn == nil && !isFmt && (isNativeWriter(implTy) || nativeEq) && m.Ret != nil {
			if name := l.nativeMethodShim(implTy, m); name != "" {
				vt.Methods[i] = name
			}
		}
		// A user io::Write that defines only `write`: std's provided
		// write_all loops over it.
		if fn == nil && m.Name == "write_all" && (implTy.Kind == TyStruct || implTy.Kind == TyEnum) {
			if wf, _, _ := l.lookupMethod(implTy, "write"); wf != nil {
				if name := l.writeAllShim(implTy); name != "" {
					vt.Methods[i] = name
				}
			}
		}
	}
	return vt
}

// isNativeWriter reports a std type whose Write impl is native, also
// through `impl<W: Write> Write for &mut W` (`&mut Vec<u8>` as `dyn Write`).
func isNativeWriter(t *Type) bool {
	switch t.Kind {
	case TyString, TyFormatter, TyStdout, TyStderr:
		return true
	case TyVec:
		return !t.IterView && t.Elem != nil && t.Elem.Kind == TyU8
	case TyRef:
		return t.Mut && t.Elem != nil && isNativeWriter(t.Elem)
	}
	return false
}

// nativeMethodShim returns a function `fn(self: &mut T, args..) -> Ret`
// whose body is the method call `self.m(args..)` on a std type T (lowered
// natively), for a vtable slot; "" when the call does not lower.
func (l *lowerer) nativeMethodShim(implTy *Type, m DynMethodSig) string {
	// `&mut Vec<u8>` as `dyn Write` (impl<W: Write> Write for &mut W): the
	// call goes to the writer itself, `(**__shim_self).m(..)`.
	recv := syntax.Expr(&syntax.UnaryExpr{Op: "*", X: shimPath("__shim_self")})
	for t := implTy; t.Kind == TyRef; t = t.Elem {
		recv = &syntax.UnaryExpr{Op: "*", X: recv}
	}
	call := &syntax.MethodCallExpr{Recv: recv, Method: m.Name}
	for i := range m.Params {
		call.Args = append(call.Args, shimPath(fmt.Sprintf("__shim_a%d", i)))
	}
	// `other: &Self` of PartialEq (an `impl Eq` value) is erased to `&()` in
	// the dyn signature: the shim takes the concrete type.
	if (m.Name == "eq" || m.Name == "ne") && len(m.Params) == 1 && m.Params[0].Kind == TyRef && m.Params[0].Elem != nil && m.Params[0].Elem.Kind == TyUnit {
		m.Params = []*Type{{Kind: TyRef, Elem: implTy}}
	}
	return l.shimFn("gr_shim_"+implTy.Mangle()+"__"+sanitizeIdent(m.Name), implTy, m, call)
}

func shimPath(s string) syntax.Expr {
	return &syntax.PathExpr{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: s}}}}
}

// shimFn lowers `fn name(__shim_self: &mut T, __shim_a0.., ) -> m.Ret { body }`
// once; "" when the body does not lower.
func (l *lowerer) shimFn(name string, implTy *Type, m DynMethodSig, body syntax.Expr) string {
	if _, ok := l.fnMap[name]; ok {
		return name
	}
	selfT := &Type{Kind: TyRef, Elem: implTy, Mut: true}
	mfn := &Function{Name: name, Rust: m.Name, RetType: m.Ret, Locals: []Local{{ID: 0, Name: "_ret", Type: m.Ret, Mut: true}}}
	fb := &fnBuilder{
		l:           l,
		fn:          mfn,
		mod:         l.cp.Crate.Root,
		terminated:  map[BlockID]bool{},
		localFns:    map[string]*interp.FnDef{},
		localConsts: map[string]*syntax.ConstItem{},
		localTypes:  map[string]*interp.TypeDef{},
		movedLocals: map[LocalID]bool{},
	}
	fb.cur = fb.newBlock()
	fb.pushScope()
	selfID := fb.newLocal("__shim_self", selfT, false)
	mfn.Params = append(mfn.Params, selfID)
	fb.bindName("__shim_self", selfID)
	for i, pt := range m.Params {
		an := fmt.Sprintf("__shim_a%d", i)
		id := fb.newLocal(an, pt, false)
		mfn.Params = append(mfn.Params, id)
		fb.bindName(an, id)
	}
	l.fnMap[name] = mfn
	v := fb.lowerExpr(body, m.Ret)
	if fb.err != nil {
		delete(l.fnMap, name)
		return ""
	}
	if !fb.termSet(fb.cur) {
		fb.emitAssign(Place{Local: 0, Type: m.Ret}, Rvalue{Kind: RvUse, Left: fb.coerce(v, m.Ret), Type: m.Ret})
		fb.terminate(Terminator{Kind: TermReturn})
	}
	l.prog.Functions = append(l.prog.Functions, mfn)
	return name
}

// writeAllShimSrc is std's io::Write::write_all, for a type that implements
// only `write` (a short write advances, a zero-length one fails).
const writeAllShimSrc = `fn f() -> () { {
	let mut buf = __shim_a0;
	while !buf.is_empty() {
		match __shim_self.write(buf) {
			Ok(0) => return Err(::std::__gorust_io::IoError::msg(::std::io::ErrorKind::WriteZero, "failed to write whole buffer")),
			Ok(n) => buf = &buf[n..],
			Err(e) => return Err(e),
		}
	}
	Ok(())
} }`

// writeAllShim returns `fn(self: &mut T, buf: &[u8]) -> io::Result<()>`
// looping over T's own `write`, as std's provided io::Write::write_all does.
func (l *lowerer) writeAllShim(implTy *Type) string {
	f, err := syntax.ParseFile("<write_all>", writeAllShimSrc, syntax.Edition2021)
	if err != nil || len(f.Items) != 1 {
		return ""
	}
	fi, ok := f.Items[0].(*syntax.FnItem)
	if !ok || fi.Body == nil || len(fi.Body.Stmts) != 1 {
		return ""
	}
	es, ok := fi.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return ""
	}
	byteSl := &Type{Kind: TySlice, Elem: U8Ty}
	m := DynMethodSig{Name: "write_all", Params: []*Type{byteSl}, Ret: &Type{Kind: TyResult, Ok: UnitTy, Err: l.ioErrTy()}}
	return l.shimFn("gr_shim_"+implTy.Mangle()+"__write_all", implTy, m, es.Expr)
}

// closureParamType is the type of an annotated closure parameter. One with
// inference holes (winnow's dispatch!: `move |i: &mut _|`) takes the
// checker's type of the binding when it has one.
func (fb *fnBuilder) closureParamType(p syntax.ClosureParam) *Type {
	if ip, ok := p.Pat.(*syntax.IdentPat); ok && containsInfer(p.Type) {
		if t, _ := fb.l.inferredLocal(fb.def, ip, fb.tyArgs); t != nil && !fb.l.holdsPlaceholder(t, 0) {
			// The checker records an annotated reference binding by its
			// pointee (`&mut _` filled as `&str`).
			if rt, isRef := p.Type.(*syntax.RefType); isRef && t.Kind != TyRef {
				return &Type{Kind: TyRef, Elem: t, Mut: rt.Mut}
			}
			return t
		}
	}
	return fb.l.resolveType(p.Type, fb.mod, fb.selfTy, fb.tyArgs)
}

// coerceToDynTrait converts `&T`, `&mut T`, `Box<T>`, or `Rc<T>` into a `TyDynTrait` fat pointer.
func (fb *fnBuilder) coerceToDynTrait(op Operand, dynTy *Type) Operand {
	got := op.Type()
	if got == nil || dynTy == nil {
		return op
	}
	if got.Kind == TyDynTrait && got.Name == dynTy.Name {
		return op
	}
	if got.Kind == TyDynTrait {
		// Trait-object upcasting (`&dyn Sub` as `&dyn Super`).
		return fb.dynUpcast(op, dynTy)
	}
	var dataOp Operand
	var implTy *Type
	switch got.Kind {
	case TyRef, TyBox, TyPtr:
		implTy = got.Elem
		dataOp = op
		if got.Kind == TyBox && dynTy.DynOwned {
			fb.markMoved(op)
		}
	case TyRc:
		implTy = got.Elem
		p := fb.derefPlace(fb.toPlace(op))
		dataOp = Operand{Kind: OpCopy, Place: fb.refOfPlace(p, false)}
		if dynTy.DynRc {
			// The Rc's count moves into the `Rc<dyn Trait>`.
			fb.markMoved(op)
		}
	default:
		// Owned value coerced directly to `dyn Trait` (e.g. `NoDrop::new(val)` inside `Box<NoDrop<dyn Trait>>`):
		// heap-allocate via `box_new` so `dyn.data` outlives the current stack frame!
		implTy = got
		fb.markMoved(op)
		bt := &Type{Kind: TyBox, Elem: implTy}
		btmp := fb.newTemp(bt)
		fb.emitAssign(btmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{op}, Type: bt})
		dataOp = Operand{Kind: OpCopy, Place: btmp}
	}
	if implTy == nil {
		implTy = UnitTy
	}
	// If implTy itself is already TyDynTrait (e.g. `&Box<dyn T>` -> `&dyn T`), just deref!
	if implTy.Kind == TyDynTrait && implTy.Name == dynTy.Name {
		dp := fb.derefPlace(fb.toPlace(op))
		dp.Type = dynTy
		return Operand{Kind: OpCopy, Place: dp}
	}
	if implTy.Kind == TyDynTrait && (got.Kind == TyRef || got.Kind == TyBox) {
		// `&*rc` of an `Rc<dyn Sub>` wanted as `&dyn Super`: upcast the object.
		return fb.dynUpcast(Operand{Kind: OpCopy, Place: fb.derefPlace(fb.toPlace(op))}, dynTy)
	}
	vt := fb.l.ensureVTable(dynTy, implTy)
	tmp := fb.newTemp(dynTy)
	fb.emitAssign(tmp, Rvalue{
		Kind:      RvIntrinsic,
		Intrinsic: "dyn_make",
		AggName:   vt.Name,
		Elems:     []Operand{dataOp},
		Type:      dynTy,
	})
	return Operand{Kind: OpCopy, Place: tmp}
}

// ---------------------------------------------------------------------------
// Capturing Closures
// ---------------------------------------------------------------------------

// collectFreeVars walks an AST expression and collects free identifier references
// not shadowed by `bound`, which of them are mutated, and which are used by
// value (moved: passed as an argument, stored into an aggregate or `let`, or
// returned), which makes a non-Copy capture by-value as in Rust.
func collectFreeVars(e syntax.Expr, bound map[string]bool) ([]string, map[string]bool, map[string]bool) {
	seen := map[string]bool{}
	mutated := map[string]bool{}
	moved := map[string]bool{}
	var order []string
	addRef := func(name string, mut bool) {
		if bound[name] || name == "_" {
			return
		}
		if !seen[name] {
			seen[name] = true
			order = append(order, name)
		}
		if mut {
			mutated[name] = true
		}
	}
	var bindPatNames func(p syntax.Pat, m map[string]bool)
	bindPatNames = func(p syntax.Pat, m map[string]bool) {
		if p == nil {
			return
		}
		switch x := p.(type) {
		case *syntax.IdentPat:
			if x.Name != "_" && x.Name != "None" && (len(x.Name) == 0 || x.Name[0] < 'A' || x.Name[0] > 'Z') {
				m[x.Name] = true
			}
			bindPatNames(x.Sub, m)
		case *syntax.ParenPat:
			bindPatNames(x.Elem, m)
		case *syntax.RefPat:
			bindPatNames(x.Elem, m)
		case *syntax.TuplePat:
			for _, el := range x.Elems {
				bindPatNames(el, m)
			}
		case *syntax.TupleStructPat:
			for _, el := range x.Elems {
				bindPatNames(el, m)
			}
		case *syntax.StructPat:
			for _, f := range x.Fields {
				if f.Pat != nil {
					bindPatNames(f.Pat, m)
				} else {
					m[f.Name] = true
				}
			}
		case *syntax.SlicePat:
			for _, el := range x.Elems {
				bindPatNames(el, m)
			}
		case *syntax.OrPat:
			if len(x.Alts) > 0 {
				bindPatNames(x.Alts[0], m)
			}
		}
	}
	var rootIdent func(ex syntax.Expr) string
	rootIdent = func(ex syntax.Expr) string {
		switch x := unwrapParens(ex).(type) {
		case *syntax.PathExpr:
			if len(x.Path.Segments) == 1 && x.Path.QSelf == nil {
				return x.Path.Segments[0].Name
			}
		case *syntax.FieldExpr:
			return rootIdent(x.X)
		case *syntax.IndexExpr:
			return rootIdent(x.X)
		case *syntax.UnaryExpr:
			if x.Op == "*" {
				return rootIdent(x.X)
			}
		}
		return ""
	}
	copyMap := func(m map[string]bool) map[string]bool {
		c := make(map[string]bool, len(m))
		for k, v := range m {
			c[k] = v
		}
		return c
	}
	var walk func(ex syntax.Expr, scope map[string]bool)
	// use walks ex where its value is consumed: a bare free variable there moves.
	use := func(ex syntax.Expr, scope map[string]bool) {
		if pe, ok := unwrapParens(ex).(*syntax.PathExpr); ok && len(pe.Path.Segments) == 1 && pe.Path.QSelf == nil {
			if nm := pe.Path.Segments[0].Name; !scope[nm] && !bound[nm] {
				moved[nm] = true
			}
		}
		walk(ex, scope)
	}
	walk = func(ex syntax.Expr, scope map[string]bool) {
		if ex == nil {
			return
		}
		switch x := ex.(type) {
		case *syntax.ParenExpr:
			walk(x.X, scope)
		case *syntax.PathExpr:
			if len(x.Path.Segments) == 1 && x.Path.QSelf == nil {
				addRef(x.Path.Segments[0].Name, false)
			}
		case *syntax.UnaryExpr:
			walk(x.X, scope)
		case *syntax.RefExpr:
			if x.Mut {
				if nm := rootIdent(x.X); nm != "" {
					addRef(nm, true)
				}
			}
			walk(x.X, scope)
		case *syntax.BinaryExpr:
			walk(x.L, scope)
			walk(x.R, scope)
		case *syntax.AssignExpr:
			if nm := rootIdent(x.L); nm != "" {
				addRef(nm, true)
			}
			walk(x.L, scope)
			walk(x.R, scope)
		case *syntax.CastExpr:
			walk(x.X, scope)
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				use(el, scope)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				use(el, scope)
			}
		case *syntax.ArrayRepeatExpr:
			walk(x.Elem, scope)
			walk(x.Len, scope)
		case *syntax.StructExpr:
			for _, f := range x.Fields {
				if f.Value != nil {
					use(f.Value, scope)
				} else {
					addRef(f.Name, false)
					if !scope[f.Name] && !bound[f.Name] {
						moved[f.Name] = true
					}
				}
			}
			walk(x.Base, scope)
		case *syntax.FieldExpr:
			walk(x.X, scope)
		case *syntax.IndexExpr:
			walk(x.X, scope)
			walk(x.Index, scope)
		case *syntax.RangeExpr:
			walk(x.Lo, scope)
			walk(x.Hi, scope)
		case *syntax.CallExpr:
			walk(x.Fn, scope)
			for _, a := range x.Args {
				use(a, scope)
			}
		case *syntax.MethodCallExpr:
			// Conservatively mark receiver mutated on common mutating methods.
			switch x.Method {
			case "push", "pop", "insert", "remove", "clear", "extend", "push_str", "sort", "reverse", "swap", "dedup", "fill", "copy_from_slice", "borrow_mut", "set", "take", "replace":
				if nm := rootIdent(x.Recv); nm != "" {
					addRef(nm, true)
				}
			}
			walk(x.Recv, scope)
			for _, a := range x.Args {
				use(a, scope)
			}
		case *syntax.BlockExpr:
			if x == nil {
				return
			}
			sc := copyMap(scope)
			for _, st := range x.Stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					use(s.Init, sc)
					if s.Else != nil {
						walk(s.Else, sc)
					}
					bindPatNames(s.Pat, sc)
				case *syntax.ExprStmt:
					walk(s.Expr, sc)
				case *syntax.MacroStmt:
					walkMacroTokens(s.Mac, sc, addRef)
				}
			}
		case *syntax.IfExpr:
			sc := copyMap(scope)
			if le, ok := x.Cond.(*syntax.LetExpr); ok {
				walk(le.X, sc)
				bindPatNames(le.Pat, sc)
			} else {
				walk(x.Cond, sc)
			}
			if x.Then != nil {
				walk(x.Then, sc)
			}
			if x.Else != nil {
				walk(x.Else, scope)
			}
		case *syntax.MatchExpr:
			walk(x.X, scope)
			for _, arm := range x.Arms {
				sc := copyMap(scope)
				bindPatNames(arm.Pat, sc)
				walk(arm.Guard, sc)
				walk(arm.Body, sc)
			}
		case *syntax.WhileExpr:
			sc := copyMap(scope)
			if le, ok := x.Cond.(*syntax.LetExpr); ok {
				walk(le.X, sc)
				bindPatNames(le.Pat, sc)
			} else {
				walk(x.Cond, sc)
			}
			if x.Body != nil {
				walk(x.Body, sc)
			}
		case *syntax.LoopExpr:
			if x.Body != nil {
				walk(x.Body, scope)
			}
		case *syntax.ForExpr:
			walk(x.Iter, scope)
			sc := copyMap(scope)
			bindPatNames(x.Pat, sc)
			if x.Body != nil {
				walk(x.Body, sc)
			}
		case *syntax.ReturnExpr:
			use(x.X, scope)
		case *syntax.BreakExpr:
			use(x.X, scope)
		case *syntax.TryExpr:
			walk(x.X, scope)
		case *syntax.AwaitExpr:
			// `fut.await` consumes the future.
			use(x.X, scope)
		case *syntax.ClosureExpr:
			sc := copyMap(scope)
			for _, p := range x.Params {
				bindPatNames(p.Pat, sc)
			}
			walk(x.Body, sc)
		case *syntax.MacroExpr:
			walkMacroTokens(x.Mac, scope, addRef)
		}
	}
	use(e, copyMap(bound))
	return order, mutated, moved
}

func walkMacroTokens(mac *syntax.MacroCall, scope map[string]bool, addRef func(string, bool)) {
	if mac == nil {
		return
	}
	for _, tok := range mac.Tokens {
		if tok.Kind == syntax.Ident && !scope[tok.Text] {
			addRef(tok.Text, false)
		}
	}
}

func isCopySimple(t *Type) bool {
	if t == nil {
		return true
	}
	switch t.Kind {
	case TyUnit, TyNever, TyBool, TyChar, TyStr, TyPtr, TyFnPtr:
		return true
	case TyRef:
		return !t.Mut
	}
	return t.IsNumeric()
}

// lowerCapturingClosure lowers a closure expression (with or without captures).
func (fb *fnBuilder) lowerCapturingClosure(cl *syntax.ClosureExpr, want *Type) Operand {
	// Determine bound parameter names.
	bound := map[string]bool{}
	for _, p := range cl.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok {
			bound[ip.Name] = true
		}
	}
	freeNames, mutSet, movedSet := collectFreeVars(cl.Body, bound)
	consumedRecvs := fb.consumingRecvCalls(cl.Body)
	// Filter to names actually bound as locals (or captured places) in enclosing function!
	type capItem struct {
		name     string
		place    Place
		byRef    bool
		isMut    bool
		moves    bool // consumed by the body: moved into the environment
		copyOnly bool // only Copy fields are read: a non-owning copy (edition 2021 field capture)
	}
	var fieldUses map[string][]string
	if cl.Move && fb.mod != nil && fb.mod.Crate != nil && fb.mod.Crate.Edition >= syntax.Edition2021 {
		fieldUses = syntax.FieldOnlyUses(cl.Body)
	}
	var caps []capItem
	for _, nm := range freeNames {
		if p, ok := fb.lookupVarPlace(nm); ok {
			if _, isCl := fb.closures[p.Local]; isCl && len(p.Projs) == 0 {
				continue
			}
			isMut := mutSet[nm]
			// A non-Copy value the body consumes is captured by value (Rust's
			// by-move capture); borrowing it would dangle once the closure
			// outlives the frame (`fn parser(logic: F) -> impl Parser { |i| f(i, logic) }`).
			movesIn := (movedSet[nm] || consumedRecvs[nm]) && !isCopySimple(p.Type) && p.Type.Kind != TyRef
			byRef := !cl.Move && !movesIn && (isMut || !isCopySimple(p.Type))
			// Edition 2021 captures `x.f` rather than `x`: a move closure that
			// only reads Copy fields copies them and leaves `x` owned (and
			// dropped) by the enclosing scope.
			copyOnly := !byRef && !movesIn && !isMut && fb.copyFieldsOnly(p.Type, fieldUses[nm])
			caps = append(caps, capItem{name: nm, place: p, byRef: byRef, isMut: isMut, moves: movesIn, copyOnly: copyOnly})
		}
	}
	if len(caps) == 0 {
		return fb.lowerStandaloneClosure(cl, want)
	}

	// Build concrete environment struct `gr_env_N`.
	fb.l.closureSeq++
	seq := fb.l.closureSeq
	envName := fmt.Sprintf("gr_env_%d", seq)
	callName := fmt.Sprintf("gr_closure_%d", seq)
	envDef := &StructDef{Name: envName, Rust: envName}
	envElems := make([]Operand, len(caps))
	for i, c := range caps {
		ft := c.place.Type
		if c.byRef {
			ft = &Type{Kind: TyRef, Elem: c.place.Type, Mut: c.isMut}
			rp := fb.refOfPlace(c.place, c.isMut)
			envElems[i] = Operand{Kind: OpCopy, Place: rp}
		} else if c.copyOnly {
			// The aggregate below consumes its operands: hand it a
			// non-owning copy so the variable stays owned by this scope.
			nt := *ft
			nt.NoDrop = true
			ft = &nt
			tmp := fb.newTemp(ft)
			fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: c.place}, Type: ft})
			envElems[i] = Operand{Kind: OpCopy, Place: tmp}
		} else {
			envElems[i] = Operand{Kind: OpCopy, Place: c.place}
			if cl.Move || c.moves {
				fb.markMoved(envElems[i])
			}
		}
		envDef.Fields = append(envDef.Fields, Field{Name: c.name, Type: ft})
	}
	// A body that consumes an owned capture can only run once (FnOnce): it
	// takes every owned capture out of the environment, flagged so that
	// dropping the environment afterwards does not drop them again.
	consuming := false
	for _, c := range caps {
		if c.moves && fb.l.needsDrop(c.place.Type) {
			consuming = true
		}
	}
	if consuming {
		envDef.Fields = append(envDef.Fields, Field{Name: "__once", Type: BoolTy})
		envDef.OnceFlag = true
		envElems = append(envElems, fb.boolOp(false))
	}
	fb.l.structMap[envName] = envDef
	fb.l.prog.Structs = append(fb.l.prog.Structs, envDef)
	envTy := &Type{Kind: TyStruct, Name: envName}
	envPtrTy := &Type{Kind: TyRef, Elem: envTy, Mut: true}

	// Determine parameter and return types from annotations or `want` (TyFnPtr or TyDynTrait Fn).
	var wantParams []*Type
	var wantRet *Type
	if sig := fb.l.dynFnSig(want); sig != nil {
		wantParams = sig.Elems
		wantRet = sig.Ret
	}
	var paramTys []*Type
	for i, p := range cl.Params {
		var pt *Type
		if p.Type != nil {
			pt = fb.closureParamType(p)
		} else if i < len(wantParams) && wantParams[i] != nil {
			pt = wantParams[i]
		} else {
			pt = I32Ty
		}
		paramTys = append(paramTys, pt)
	}
	retTy := UnitTy
	if cl.Ret != nil {
		retTy = fb.l.resolveType(cl.Ret, fb.mod, fb.selfTy, fb.tyArgs)
	} else if t := fb.l.inferredExpr(fb.def, cl.Body, fb.tyArgs); (wantRet == nil || wantRet.Kind == TyUnit) && t != nil && t.Kind != TyUnit && t.Kind != TyNever && !fb.l.holdsPlaceholder(t, 0) {
		// No annotation and no usable wanted result (tokio's poll_delay:
		// `let delay_poll = || match delay.poll(cx) { .. }` called in one
		// branch, passed to `impl FnOnce() -> R` in the other, whose open
		// R reads as `()`): the checker's type of the body is the result. A
		// truly `()`-wanted closure has a `()` body, so this never overrides
		// a real unit signature.
		retTy, wantRet = t, t
	} else if wantRet != nil {
		retTy = wantRet
	}

	mfn := &Function{Name: callName, Rust: callName, RetType: retTy}
	mfn.Locals = append(mfn.Locals, Local{ID: 0, Name: "_ret", Type: retTy, Mut: true})
	// Param 0: `_env: &mut gr_env_N`
	mfn.Locals = append(mfn.Locals, Local{ID: 1, Name: "_env", Type: envPtrTy, Mut: true})
	mfn.Params = append(mfn.Params, 1)
	for i, pt := range paramTys {
		pname := fmt.Sprintf("arg%d", i)
		if ip, ok := cl.Params[i].Pat.(*syntax.IdentPat); ok {
			pname = ip.Name
		}
		id := LocalID(len(mfn.Locals))
		mfn.Locals = append(mfn.Locals, Local{ID: id, Name: pname, Type: pt, Mut: false})
		mfn.Params = append(mfn.Params, id)
	}

	sub := &fnBuilder{
		l:              fb.l,
		fn:             mfn,
		def:            fb.def,
		mod:            fb.mod,
		selfTy:         fb.selfTy,
		tyArgs:         fb.tyArgs,
		movedLocals:    map[LocalID]bool{},
		terminated:     map[BlockID]bool{},
		closures:       map[LocalID]*syntax.ClosureExpr{},
		capturedPlaces: map[string]Place{},
		localFns:       fb.localFns,
		localConsts:    fb.localConsts,
		localTypes:     fb.localTypes,
	}
	sub.cur = sub.newBlock()
	sub.pushScope()
	// Bind captured places into `sub.capturedPlaces` projecting through `_env` (Local 1)!
	for i, c := range caps {
		ft := envDef.Fields[i].Type
		p := Place{
			Local: 1,
			Projs: []Projection{
				{Kind: ProjDeref, Type: envTy},
				{Kind: ProjField, FieldIdx: i, FieldName: c.name, Type: ft},
			},
			Type: ft,
		}
		if c.byRef {
			p.Projs = append(p.Projs, Projection{Kind: ProjDeref, Type: c.place.Type})
			p.Type = c.place.Type
		}
		sub.capturedPlaces[c.name] = p
	}
	if consuming {
		// FnOnce body: own every by-value capture as a local (declared in
		// reverse so scope exit drops the leftovers in field order, as
		// dropping the closure would), then flag the environment as taken.
		for i := len(caps) - 1; i >= 0; i-- {
			c := caps[i]
			if c.byRef || c.copyOnly || !fb.l.needsDrop(c.place.Type) {
				continue
			}
			src := sub.capturedPlaces[c.name]
			id := sub.newLocal(c.name, src.Type, true)
			sub.emitAssign(Place{Local: id, Type: src.Type}, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: src}, Type: src.Type})
			sub.bindName(c.name, id)
		}
		fi := len(envDef.Fields) - 1
		flag := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: envTy}, {Kind: ProjField, FieldIdx: fi, FieldName: "__once", Type: BoolTy}}, Type: BoolTy}
		sub.emitAssign(flag, Rvalue{Kind: RvUse, Left: sub.boolOp(true), Type: BoolTy})
	}
	for i, p := range cl.Params {
		pid := mfn.Params[i+1]
		sub.bindPat(p.Pat, Place{Local: pid, Type: mfn.Locals[pid].Type})
	}
	bodyWant := retTy
	if cl.Ret == nil && wantRet == nil {
		bodyWant = nil
	}
	retBB := sub.newBlock()
	ct := &closureReturnTarget{
		retPlace:   Place{Local: 0, Type: retTy},
		retBB:      retBB,
		retTy:      bodyWant,
		scopeDepth: 0,
	}
	sub.closureRets = append(sub.closureRets, ct)
	v := sub.lowerTail(cl.Body, bodyWant)
	sub.closureRets = sub.closureRets[:len(sub.closureRets)-1]
	if !sub.termSet(sub.cur) {
		if v.Type() != nil && v.Type().Kind != TyNever {
			sub.emitClosureReturnVal(ct, v)
		}
		sub.emitScopeDropsFrom(0)
		sub.terminate(Terminator{Kind: TermGoto, Target: retBB})
	}
	if ct.retTy != nil && ct.retTy.Kind != TyNever {
		mfn.RetType = ct.retTy
		sub.patchClosureRetType(ct, ct.retTy)
	}
	sub.cur = retBB
	sub.terminate(Terminator{Kind: TermReturn})
	sub.popScope()
	if sub.err != nil && fb.err == nil {
		fb.err = sub.err
	}

	fb.l.fnMap[callName] = mfn
	fb.l.prog.Functions = append(fb.l.prog.Functions, mfn)
	fb.l.closureTypes[envName] = &ClosureInfo{
		EnvName: envName,
		CallFn:  callName,
		Params:  paramTys,
		Ret:     mfn.RetType,
	}

	tmp := fb.newTemp(envTy)
	fb.emitAssign(tmp, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: envName, Elems: envElems, Type: envTy})
	return Operand{Kind: OpCopy, Place: tmp}
}

// consumingRecvCalls names the free locals a closure body calls a by-value
// `self` method on (`|| thread.run()` with `fn run(self)`, rayon-core's
// DefaultSpawn): Rust captures those by move even without `move`.
func (fb *fnBuilder) consumingRecvCalls(body syntax.Expr) map[string]bool {
	var out map[string]bool
	interp.VisitSyntax(body, func(n any) bool {
		mc, ok := n.(*syntax.MethodCallExpr)
		if !ok {
			return true
		}
		pe, ok := mc.Recv.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) != 1 {
			return true
		}
		name := pe.Path.Segments[0].Name
		p, found := fb.lookupVarPlace(name)
		if !found || p.Type == nil || (p.Type.Kind != TyStruct && p.Type.Kind != TyEnum) {
			return true
		}
		fn, _, _ := fb.l.lookupMethod(p.Type, mc.Method)
		if fn == nil || fn.Item == nil || fn.Item.Sig.SelfParam == nil || fn.Item.Sig.SelfParam.Ref || fn.Item.Sig.SelfParam.Type != nil {
			return true
		}
		if fb.l.derivesCopy(p.Type) {
			return true
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[name] = true
		return true
	})
	return out
}

// copyFieldsOnly reports whether fields (the fields of a value of type t a
// closure reads, none bare) are all Copy, so the closure needs only copies.
func (fb *fnBuilder) copyFieldsOnly(t *Type, fields []string) bool {
	if len(fields) == 0 || t == nil {
		return false
	}
	for _, f := range fields {
		var ft *Type
		switch t.Kind {
		case TyStruct:
			if st := fb.l.structMap[t.Name]; st != nil {
				for _, sf := range st.Fields {
					if sf.Name == f {
						ft = sf.Type
					}
				}
			}
		case TyTuple:
			if i, err := strconv.Atoi(f); err == nil && i < len(t.Elems) {
				ft = t.Elems[i]
			}
		}
		if ft == nil || !isCopySimple(ft) {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Drop Glue Synthesis
// ---------------------------------------------------------------------------

// needsDrop reports whether dropping a value of type `ty` runs any user Drop::drop impl.
func (l *lowerer) needsDrop(ty *Type) bool {
	return l.needsDropSeen(ty, map[string]bool{})
}

func (l *lowerer) needsDropSeen(ty *Type, seen map[string]bool) bool {
	if ty == nil || ty.NoDrop {
		return false
	}
	switch ty.Kind {
	case TyStruct:
		if seen[ty.Name] {
			return false
		}
		seen[ty.Name] = true
		if fn, _, _ := l.lookupTraitMethod(ty, "Drop", "drop"); fn != nil {
			return true
		}
		if st := l.structMap[ty.Name]; st != nil {
			for _, f := range st.Fields {
				if l.needsDropSeen(f.Type, seen) {
					return true
				}
			}
		}
		return false
	case TyEnum:
		if seen[ty.Name] {
			return false
		}
		seen[ty.Name] = true
		if fn, _, _ := l.lookupTraitMethod(ty, "Drop", "drop"); fn != nil {
			return true
		}
		if en := l.enumMap[ty.Name]; en != nil {
			for _, v := range en.Variants {
				for _, f := range v.Fields {
					if l.needsDropSeen(f.Type, seen) {
						return true
					}
				}
			}
		}
		return false
	case TyTuple:
		for _, el := range ty.Elems {
			if l.needsDropSeen(el, seen) {
				return true
			}
		}
		return false
	case TyArray, TyVec, TyBox, TyOption, TyHashSet:
		return l.needsDropSeen(ty.Elem, seen)
	case TyHashMap:
		return l.needsDropSeen(ty.Key, seen) || l.needsDropSeen(ty.Val, seen)
	case TyResult:
		return l.needsDropSeen(ty.Ok, seen) || l.needsDropSeen(ty.Err, seen)
	case TyDynTrait:
		return ty.DynOwned || ty.DynRc
	case TyRc, TyWeak:
		return true
	case TyRefCell, TyCell, TyUnsafeCell, TyMutex, TyRwLock:
		return l.needsDropSeen(ty.Elem, seen)
	case TyMutexGuard, TyRwGuard:
		return true
	case TyRef:
		return ty.Guard
	}
	return false
}

// ensureDropGlue synthesizes `gr_drop_<T.Mangle()>(T *self)` running Drop::drop + recursive field drops.
func (l *lowerer) ensureDropGlue(ty *Type) string {
	name := "gr_drop_" + ty.Mangle()
	if ty.Kind == TyDynTrait && ty.DynRc {
		// Same layout as `Box<dyn T>`, different drop.
		name += "__rc"
	}
	if _, exists := l.fnMap[name]; exists {
		return name
	}
	ptrTy := &Type{Kind: TyRef, Elem: ty, Mut: true}
	mfn := &Function{
		Name:    name,
		Rust:    "drop_in_place<" + ty.String() + ">",
		RetType: UnitTy,
		Locals: []Local{
			{ID: 0, Name: "_ret", Type: UnitTy, Mut: true},
			{ID: 1, Name: "_p", Type: ptrTy, Mut: true},
		},
		Params: []LocalID{1},
	}
	// Register before lowering body to handle recursive types cleanly.
	l.fnMap[name] = mfn
	l.prog.Functions = append(l.prog.Functions, mfn)

	fb := &fnBuilder{
		l:          l,
		fn:         mfn,
		mod:        l.cp.Crate.Root,
		terminated: map[BlockID]bool{},
	}
	fb.cur = fb.newBlock()
	selfVal := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}}, Type: ty}

	// 1. Run user `impl Drop for T` first (parent drops before fields in Rust!).
	if ty.Kind == TyStruct || ty.Kind == TyEnum {
		if fn, st, sub := l.lookupTraitMethod(ty, "Drop", "drop"); fn != nil {
			if mangled, err := l.enqueueFn(fn, st, sub); err == nil {
				nextBB := fb.newBlock()
				fb.terminate(Terminator{
					Kind:   TermCall,
					Callee: mangled,
					Args:   []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}},
					Next:   nextBB,
				})
				fb.cur = nextBB
			}
		}
	}

	emitFieldDrop := func(fp Place) {
		if !l.needsDrop(fp.Type) {
			return
		}
		fp = fb.alignedForDrop(fp)
		dg := l.ensureDropGlue(fp.Type)
		rp := fb.refOfPlace(fp, true)
		nextBB := fb.newBlock()
		fb.terminate(Terminator{
			Kind:   TermCall,
			Callee: dg,
			Args:   []Operand{{Kind: OpCopy, Place: rp}},
			Next:   nextBB,
		})
		fb.cur = nextBB
	}

	// 2. Recursively drop fields/elements in declaration order.
	switch ty.Kind {
	case TyStruct:
		if st := l.structMap[ty.Name]; st != nil {
			if st.OnceFlag && len(st.Fields) > 0 {
				fi := len(st.Fields) - 1
				flag := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: fi, FieldName: st.Fields[fi].Name, Type: BoolTy}}, Type: BoolTy}
				dropBB, doneBB := fb.newBlock(), fb.newBlock()
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: flag}, Targets: []SwitchTarget{{Value: 1, Target: doneBB}}, Otherwise: dropBB})
				fb.cur = doneBB
				fb.terminate(Terminator{Kind: TermReturn})
				fb.cur = dropBB
			}
			for fi, f := range st.Fields {
				if l.needsDrop(f.Type) {
					fp := Place{
						Local: 1,
						Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: fi, FieldName: f.Name, Type: f.Type}},
						Type:  f.Type,
					}
					emitFieldDrop(fp)
				}
			}
		}
	case TyTuple:
		for i, et := range ty.Elems {
			if l.needsDrop(et) {
				fp := Place{
					Local: 1,
					Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: i, Type: et}},
					Type:  et,
				}
				emitFieldDrop(fp)
			}
		}
	case TyRc:
		isLast := fb.newTemp(BoolTy)
		fb.emitAssign(isLast, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_release", Elems: []Operand{{Kind: OpCopy, Place: selfVal}}, Type: BoolTy})
		dropBB, exitBB := fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: isLast}, Targets: []SwitchTarget{{Value: 1, Target: dropBB}}, Otherwise: exitBB})
		fb.cur = dropBB
		if l.needsDrop(ty.Elem) {
			emitFieldDrop(Place{
				Local: 1,
				Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjDeref, Type: ty.Elem}},
				Type:  ty.Elem,
			})
		}
		fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
		fb.cur = exitBB
	case TyWeak:
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "weak_release", Elems: []Operand{{Kind: OpCopy, Place: selfVal}}, Type: UnitTy})
	case TyRefCell, TyCell, TyUnsafeCell, TyMutex, TyRwLock:
		if l.needsDrop(ty.Elem) {
			vt := &Type{Kind: TyRef, Elem: ty.Elem, Mut: true}
			vp := fb.newTemp(vt)
			fb.emitAssign(vp, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_val_ptr", Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: vt})
			emitFieldDrop(fb.derefPlace(vp))
		}
	case TyHashMap:
		kd, vd := "", ""
		if l.needsDrop(ty.Key) {
			kd = l.ensureDropGlue(ty.Key)
		}
		if l.needsDrop(ty.Val) {
			vd = l.ensureDropGlue(ty.Val)
		}
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hashmap_drop_elems", AggName: kd + "|" + vd, Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: UnitTy})
	case TyHashSet:
		ed := ""
		if l.needsDrop(ty.Elem) {
			ed = l.ensureDropGlue(ty.Elem)
		}
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "hashset_drop_elems", AggName: ed, Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: UnitTy})
	case TyBox:
		if l.needsDrop(ty.Elem) {
			fp := Place{
				Local: 1,
				Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjDeref, Type: ty.Elem}},
				Type:  ty.Elem,
			}
			emitFieldDrop(fp)
		}
	case TyArray:
		if l.needsDrop(ty.Elem) && ty.Len > 0 {
			idx := fb.newTemp(UsizeTy)
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(ty.Len, UsizeTy), Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			fp := Place{
				Local: 1,
				Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjIndex, IndexLocal: idx.Local, Type: ty.Elem}},
				Type:  ty.Elem,
			}
			emitFieldDrop(fp)
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
		}
	case TyVec:
		if l.needsDrop(ty.Elem) {
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: selfVal, Type: UsizeTy})
			idx := fb.newTemp(UsizeTy)
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			fp := Place{
				Local: 1,
				Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjIndex, IndexLocal: idx.Local, Type: ty.Elem}},
				Type:  ty.Elem,
			}
			emitFieldDrop(fp)
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
		}
	case TyOption:
		if l.needsDrop(ty.Elem) {
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: selfVal, Type: I32Ty})
			someBB, exitBB := fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: exitBB})
			fb.cur = someBB
			fp := Place{
				Local: 1,
				Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: ty.Elem}},
				Type:  ty.Elem,
			}
			emitFieldDrop(fp)
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = exitBB
		}
	case TyResult:
		// The live payload drops: Ok (tag 1) or Err (tag 0).
		dropOk, dropErr := l.needsDrop(ty.Ok), ty.Err != nil && l.needsDrop(ty.Err)
		if dropOk || dropErr {
			disc := fb.newTemp(I32Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: selfVal, Type: I32Ty})
			okBB, errBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
			fb.cur = okBB
			if dropOk {
				emitFieldDrop(Place{
					Local: 1,
					Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: ty.Ok}},
					Type:  ty.Ok,
				})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = errBB
			if dropErr {
				emitFieldDrop(Place{
					Local: 1,
					Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: 0, FieldName: "err", Type: ty.Err}},
					Type:  ty.Err,
				})
			}
			fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			fb.cur = exitBB
		}
	case TyEnum:
		if en := l.enumMap[ty.Name]; en != nil {
			disc := fb.newTemp(I64Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: selfVal, Type: I64Ty})
			exitBB := fb.newBlock()
			var targets []SwitchTarget
			var varBBs []struct {
				vi int
				bb BlockID
			}
			for vi, v := range en.Variants {
				anyDrop := false
				for _, f := range v.Fields {
					if l.needsDrop(f.Type) {
						anyDrop = true
						break
					}
				}
				if anyDrop {
					vbb := fb.newBlock()
					targets = append(targets, SwitchTarget{Value: v.Disc, Target: vbb})
					varBBs = append(varBBs, struct {
						vi int
						bb BlockID
					}{vi, vbb})
				}
			}
			if len(targets) > 0 {
				fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: targets, Otherwise: exitBB})
				for _, vb := range varBBs {
					fb.cur = vb.bb
					v := en.Variants[vb.vi]
					for fi, f := range v.Fields {
						if l.needsDrop(f.Type) {
							fp := Place{
								Local: 1,
								Projs: []Projection{
									{Kind: ProjDeref, Type: ty},
									{Kind: ProjDowncast, VariantIdx: vb.vi, Type: ty},
									{Kind: ProjField, FieldIdx: fi, FieldName: f.Name, Type: f.Type},
								},
								Type: f.Type,
							}
							emitFieldDrop(fp)
						}
					}
					fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
				}
				fb.cur = exitBB
			}
		}
	case TyDynTrait:
		intr := "dyn_drop"
		if ty.DynRc {
			intr = "dyn_rc_drop"
		}
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: intr, Elems: []Operand{{Kind: OpCopy, Place: selfVal}}, Type: UnitTy})
	case TyRef:
		if ty.Guard {
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_guard_release", Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: UnitTy})
		}
	case TyMutexGuard:
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "mutex_guard_drop", Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: UnitTy})
	case TyRwGuard:
		fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "rwguard_drop", Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: UnitTy})
	}
	fb.terminate(Terminator{Kind: TermReturn})
	return name
}

// ---------------------------------------------------------------------------
// Deep Clone Synthesis (#[derive(Clone)] + deep Vec/Box/Option/Result/Tuple/Array clone)
// ---------------------------------------------------------------------------

// needsDeepClone reports whether cloning a value of type `ty` requires more than a bitwise copy.
func (l *lowerer) needsDeepClone(ty *Type) bool {
	return l.needsDeepCloneSeen(ty, map[string]bool{})
}

// cloneOfPlace lowers `Clone::clone(&p)`: the type's clone glue (a user
// impl, derived field-by-field clones, refcount bumps), else a bitwise copy
// into a fresh temp.
func (fb *fnBuilder) cloneOfPlace(p Place) Operand {
	tmp := fb.newTemp(p.Type)
	if !fb.l.needsDeepClone(p.Type) {
		fb.emitAssign(tmp, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: p}, Type: p.Type})
		return Operand{Kind: OpCopy, Place: tmp}
	}
	cfn := fb.l.ensureCloneFn(p.Type)
	refP := fb.refOfPlace(p, false)
	nextBB := fb.newBlock()
	fb.terminate(Terminator{Kind: TermCall, Callee: cfn, Args: []Operand{{Kind: OpCopy, Place: refP}}, Dest: &tmp, Next: nextBB})
	fb.cur = nextBB
	return Operand{Kind: OpCopy, Place: tmp}
}

func (l *lowerer) needsDeepCloneSeen(ty *Type, seen map[string]bool) bool {
	if ty == nil {
		return false
	}
	switch ty.Kind {
	case TyVec, TyString, TyBox, TyRc, TyWeak, TyHashMap, TyHashSet:
		return true
	case TyDynTrait:
		// `Arc<dyn PrefilterI>` (aho-corasick's derived-Clone Prefilter).
		return ty.DynRc
	case TyStruct:
		if seen[ty.Name] {
			return false
		}
		seen[ty.Name] = true
		if l.derivesCopy(ty) {
			return false
		}
		if fn, _, _ := l.lookupTraitMethod(ty, "Clone", "clone"); fn != nil {
			return true
		}
		if st := l.structMap[ty.Name]; st != nil {
			for _, f := range st.Fields {
				if l.needsDeepCloneSeen(f.Type, seen) {
					return true
				}
			}
		}
		return false
	case TyEnum:
		if seen[ty.Name] {
			return false
		}
		seen[ty.Name] = true
		if l.derivesCopy(ty) {
			return false
		}
		if fn, _, _ := l.lookupTraitMethod(ty, "Clone", "clone"); fn != nil {
			return true
		}
		if en := l.enumMap[ty.Name]; en != nil {
			for _, v := range en.Variants {
				for _, f := range v.Fields {
					if l.needsDeepCloneSeen(f.Type, seen) {
						return true
					}
				}
			}
		}
		return false
	case TyTuple:
		for _, el := range ty.Elems {
			if l.needsDeepCloneSeen(el, seen) {
				return true
			}
		}
		return false
	case TyArray, TyOption, TyRefCell, TyCell:
		return l.needsDeepCloneSeen(ty.Elem, seen)
	case TyResult:
		return l.needsDeepCloneSeen(ty.Ok, seen) || l.needsDeepCloneSeen(ty.Err, seen)
	}
	return false
}

// derivesCopy reports whether struct / enum ty derives both Copy and
// Clone: its derived Clone is then a bitwise copy (`*self`), never calling
// the fields' Clone impls.
func (l *lowerer) derivesCopy(ty *Type) bool {
	src, ok := l.adtSrc[ty.Name]
	if !ok || src.def == nil {
		return false
	}
	var attrs []syntax.Attr
	switch it := src.def.Item.(type) {
	case *syntax.StructItem:
		attrs = it.Attrs
	case *syntax.EnumItem:
		attrs = it.Attrs
	default:
		return false
	}
	copyD, cloneD := false, false
	for _, a := range attrs {
		if a.Path != "derive" {
			continue
		}
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident {
				copyD = copyD || t.Text == "Copy"
				cloneD = cloneD || t.Text == "Clone"
			}
		}
	}
	return copyD && cloneD
}

// ensureCloneFn synthesizes `gr_clone_<T.Mangle()>(const T *self) -> T` implementing deep Clone.
func (l *lowerer) ensureCloneFn(ty *Type) string {
	// If `ty` has an explicit user `impl Clone for T`, use it directly!
	if ty.Kind == TyStruct || ty.Kind == TyEnum {
		if fn, st, sub := l.lookupTraitMethod(ty, "Clone", "clone"); fn != nil {
			if mangled, err := l.enqueueFn(fn, st, sub); err == nil {
				return mangled
			}
		}
	}
	name := "gr_clone_" + ty.Mangle()
	if _, exists := l.fnMap[name]; exists {
		return name
	}
	ptrTy := &Type{Kind: TyRef, Elem: ty, Mut: false}
	mfn := &Function{
		Name:    name,
		Rust:    "clone<" + ty.String() + ">",
		RetType: ty,
		Locals: []Local{
			{ID: 0, Name: "_ret", Type: ty, Mut: true},
			{ID: 1, Name: "_p", Type: ptrTy, Mut: false},
		},
		Params: []LocalID{1},
	}
	// Register before lowering body so recursive types (e.g. syn::Type, TokenTree::Group) terminate cleanly.
	l.fnMap[name] = mfn
	l.prog.Functions = append(l.prog.Functions, mfn)

	fb := &fnBuilder{
		l:           l,
		fn:          mfn,
		mod:         l.cp.Crate.Root,
		terminated:  map[BlockID]bool{},
		movedLocals: map[LocalID]bool{},
	}
	fb.cur = fb.newBlock()
	selfVal := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}}, Type: ty}
	retPlace := Place{Local: 0, Type: ty}

	clonePlace := func(fp Place) Operand {
		if !l.needsDeepClone(fp.Type) {
			return Operand{Kind: OpCopy, Place: fp}
		}
		cfn := l.ensureCloneFn(fp.Type)
		rp := fb.refOfPlace(fp, false)
		dst := fb.newTemp(fp.Type)
		nextBB := fb.newBlock()
		fb.terminate(Terminator{
			Kind:   TermCall,
			Callee: cfn,
			Args:   []Operand{{Kind: OpCopy, Place: rp}},
			Dest:   &dst,
			Next:   nextBB,
		})
		fb.cur = nextBB
		return Operand{Kind: OpCopy, Place: dst}
	}

	switch ty.Kind {
	case TyString:
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "string_clone", Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: ty})
	case TyRc:
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_clone", Elems: []Operand{{Kind: OpCopy, Place: selfVal}}, Type: ty})
	case TyDynTrait:
		// Only an `Rc<dyn Tr>` / `Arc<dyn Tr>` reaches here (needsDeepClone):
		// the clone bumps the count.
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "rc_clone", Elems: []Operand{{Kind: OpCopy, Place: selfVal}}, Type: ty})
	case TyWeak:
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "weak_clone", Elems: []Operand{{Kind: OpCopy, Place: selfVal}}, Type: ty})
	case TyBox:
		inner := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjDeref, Type: ty.Elem}}, Type: ty.Elem}
		cv := clonePlace(inner)
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "box_new", Elems: []Operand{cv}, Type: ty})
	case TyHashMap, TyHashSet:
		src := `{ for __x in __m.iter() { __n.insert(__x.clone()); } __n }`
		if ty.Kind == TyHashMap {
			src = `{ for (__k, __v) in __m.iter() { __n.insert(__k.clone(), __v.clone()); } __n }`
		}
		fresh := fb.newMapSetLike(ty)
		res := fb.lowerTemplate(src, []tmplBind{{"__m", Operand{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, {"__n", fresh}}, nil, ty, syntax.Pos{})
		fb.emitAssign(retPlace, Rvalue{Kind: RvUse, Left: res, Type: ty})
	case TyVec:
		if !l.needsDeepClone(ty.Elem) {
			fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_clone", Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: ty})
		} else {
			lenP := fb.newTemp(UsizeTy)
			fb.emitAssign(lenP, Rvalue{Kind: RvLen, Place: selfVal, Type: UsizeTy})
			outV := fb.newTemp(ty)
			fb.emitAssign(outV, Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_with_capacity", Elems: []Operand{{Kind: OpCopy, Place: lenP}}, Type: ty})
			idx := fb.newTemp(UsizeTy)
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
			condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = condBB
			cmp := fb.newTemp(BoolTy)
			fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: Operand{Kind: OpCopy, Place: lenP}, Type: BoolTy})
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
			fb.cur = bodyBB
			fp := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjIndex, IndexLocal: idx.Local, Type: ty.Elem}}, Type: ty.Elem}
			cv := clonePlace(fp)
			refOut := fb.refOfPlace(outV, true)
			fb.emitEval(Rvalue{Kind: RvIntrinsic, Intrinsic: "vec_push", Elems: []Operand{{Kind: OpCopy, Place: refOut}, cv}, Type: UnitTy})
			nxt := fb.newTemp(UsizeTy)
			fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
			fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
			fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
			fb.cur = exitBB
			fb.emitAssign(retPlace, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: outV}, Type: ty})
		}
	case TyOption:
		disc := fb.newTemp(I32Ty)
		fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: selfVal, Type: I32Ty})
		someBB, noneBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: someBB}}, Otherwise: noneBB})
		fb.cur = someBB
		fp := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: 0, FieldName: "val", Type: ty.Elem}}, Type: ty.Elem}
		cv := clonePlace(fp)
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_some", Elems: []Operand{cv}, Type: ty})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = noneBB
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "option_none", Type: ty})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = joinBB
	case TyResult:
		disc := fb.newTemp(I32Ty)
		fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: selfVal, Type: I32Ty})
		okBB, errBB, joinBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: []SwitchTarget{{Value: 1, Target: okBB}}, Otherwise: errBB})
		fb.cur = okBB
		okP := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: 0, FieldName: "ok", Type: ty.Ok}}, Type: ty.Ok}
		cvOk := clonePlace(okP)
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_ok", Elems: []Operand{cvOk}, Type: ty})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = errBB
		errP := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: 1, FieldName: "err", Type: ty.Err}}, Type: ty.Err}
		cvErr := clonePlace(errP)
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "result_err", Elems: []Operand{cvErr}, Type: ty})
		fb.terminate(Terminator{Kind: TermGoto, Target: joinBB})
		fb.cur = joinBB
	case TyTuple:
		elems := make([]Operand, len(ty.Elems))
		for i, et := range ty.Elems {
			fp := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: i, Type: et}}, Type: et}
			elems[i] = clonePlace(fp)
		}
		fb.emitAssign(retPlace, Rvalue{Kind: RvAggregate, AggKind: AggTuple, Elems: elems, Type: ty})
	case TyArray:
		idx := fb.newTemp(UsizeTy)
		fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: fb.intOp(0, UsizeTy), Type: UsizeTy})
		condBB, bodyBB, exitBB := fb.newBlock(), fb.newBlock(), fb.newBlock()
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = condBB
		cmp := fb.newTemp(BoolTy)
		fb.emitAssign(cmp, Rvalue{Kind: RvBinary, Op: "<", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(ty.Len, UsizeTy), Type: BoolTy})
		fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: cmp}, Targets: []SwitchTarget{{Value: 1, Target: bodyBB}}, Otherwise: exitBB})
		fb.cur = bodyBB
		srcP := Place{Local: 1, Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjIndex, IndexLocal: idx.Local, Type: ty.Elem}}, Type: ty.Elem}
		cv := clonePlace(srcP)
		dstP := Place{Local: 0, Projs: []Projection{{Kind: ProjIndex, IndexLocal: idx.Local, Type: ty.Elem}}, Type: ty.Elem}
		fb.emitAssign(dstP, Rvalue{Kind: RvUse, Left: cv, Type: ty.Elem})
		nxt := fb.newTemp(UsizeTy)
		fb.emitAssign(nxt, Rvalue{Kind: RvBinary, Op: "+", Left: Operand{Kind: OpCopy, Place: idx}, Right: fb.intOp(1, UsizeTy), Type: UsizeTy})
		fb.emitAssign(idx, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: nxt}, Type: UsizeTy})
		fb.terminate(Terminator{Kind: TermGoto, Target: condBB})
		fb.cur = exitBB
	case TyRefCell:
		refT := &Type{Kind: TyRef, Elem: ty.Elem}
		bor := fb.newTemp(refT)
		fb.emitAssign(bor, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_borrow", Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: refT})
		valP := fb.derefPlace(bor)
		cv := clonePlace(valP)
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "refcell_new", Elems: []Operand{cv}, Type: ty})
	case TyCell:
		got := fb.newTemp(ty.Elem)
		fb.emitAssign(got, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_get", Elems: []Operand{{Kind: OpCopy, Place: Place{Local: 1, Type: ptrTy}}}, Type: ty.Elem})
		cv := clonePlace(got)
		fb.emitAssign(retPlace, Rvalue{Kind: RvIntrinsic, Intrinsic: "cell_new", Elems: []Operand{cv}, Type: ty})
	case TyStruct:
		if st := l.structMap[ty.Name]; st != nil {
			elems := make([]Operand, len(st.Fields))
			for fi, f := range st.Fields {
				fp := Place{
					Local: 1,
					Projs: []Projection{{Kind: ProjDeref, Type: ty}, {Kind: ProjField, FieldIdx: fi, FieldName: f.Name, Type: f.Type}},
					Type:  f.Type,
				}
				elems[fi] = clonePlace(fp)
			}
			fb.emitAssign(retPlace, Rvalue{Kind: RvAggregate, AggKind: AggStruct, AggName: ty.Name, Elems: elems, Type: ty})
		} else {
			fb.emitAssign(retPlace, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: selfVal}, Type: ty})
		}
	case TyEnum:
		if en := l.enumMap[ty.Name]; en != nil && len(en.Variants) > 0 {
			disc := fb.newTemp(I64Ty)
			fb.emitAssign(disc, Rvalue{Kind: RvDiscriminant, Place: selfVal, Type: I64Ty})
			exitBB := fb.newBlock()
			var targets []SwitchTarget
			var varBBs []BlockID
			for vi, v := range en.Variants {
				vbb := fb.newBlock()
				varBBs = append(varBBs, vbb)
				if vi < len(en.Variants)-1 {
					targets = append(targets, SwitchTarget{Value: v.Disc, Target: vbb})
				}
			}
			fb.terminate(Terminator{Kind: TermSwitchInt, Discr: Operand{Kind: OpCopy, Place: disc}, Targets: targets, Otherwise: varBBs[len(varBBs)-1]})
			for vi, v := range en.Variants {
				fb.cur = varBBs[vi]
				elems := make([]Operand, len(v.Fields))
				for fi, f := range v.Fields {
					fp := Place{
						Local: 1,
						Projs: []Projection{
							{Kind: ProjDeref, Type: ty},
							{Kind: ProjDowncast, VariantIdx: vi, Type: ty},
							{Kind: ProjField, FieldIdx: fi, FieldName: f.Name, Type: f.Type},
						},
						Type: f.Type,
					}
					elems[fi] = clonePlace(fp)
				}
				fb.emitAssign(retPlace, Rvalue{Kind: RvAggregate, AggKind: AggEnum, AggName: ty.Name, VariantIdx: vi, Elems: elems, Type: ty})
				fb.terminate(Terminator{Kind: TermGoto, Target: exitBB})
			}
			fb.cur = exitBB
		} else {
			fb.emitAssign(retPlace, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: selfVal}, Type: ty})
		}
	default:
		fb.emitAssign(retPlace, Rvalue{Kind: RvUse, Left: Operand{Kind: OpCopy, Place: selfVal}, Type: ty})
	}
	fb.terminate(Terminator{Kind: TermReturn})
	return name
}

// selfSizedWhere reports a `where Self: Sized` clause: such a method is not
// part of the trait object (aho-corasick's `Automaton::try_find_iter`).
func selfSizedWhere(g syntax.Generics) bool {
	for _, wp := range g.Where {
		pt, ok := wp.Type.(*syntax.PathType)
		if !ok || pt.Path == nil || len(pt.Path.Segments) != 1 || pt.Path.Segments[0].Name != "Self" {
			continue
		}
		for _, b := range wp.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" && !b.Maybe {
				return true
			}
		}
	}
	return false
}

// dynFnSig is the signature a closure wanted as t takes: t itself for a fn
// pointer, the call method's for a `dyn Fn(A) -> R` (whose Type carries no
// Elems/Ret: `Arc<dyn Fn() -> String>` from `|| "x".into()`), else nil.
func (l *lowerer) dynFnSig(t *Type) *Type {
	if t == nil {
		return nil
	}
	if t.Kind == TyFnPtr || t.Kind == TyDynTrait && (t.Ret != nil || len(t.Elems) > 0) {
		return t
	}
	if t.Kind != TyDynTrait {
		return nil
	}
	def := l.dynMap[t.Name]
	if def == nil || (def.Trait != "Fn" && def.Trait != "FnMut" && def.Trait != "FnOnce") || len(def.Methods) != 1 {
		return nil
	}
	return &Type{Kind: TyFnPtr, Elems: def.Methods[0].Params, Ret: def.Methods[0].Ret}
}
