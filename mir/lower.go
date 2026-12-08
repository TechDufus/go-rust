package mir

import (
	"fmt"
	"math"
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// Lower lowers a loaded and statically checked Rust crate into monomorphized MIR.
func Lower(cp *interp.CheckedProgram) (*Program, error) {
	l := &lowerer{
		cp:         cp,
		prog:       &Program{},
		structMap:  map[string]*StructDef{},
		enumMap:    map[string]*EnumDef{},
		fnMap:      map[string]*Function{},
		externMap:  map[string]*ExternFn{},
		staticMap:  map[string]*StaticDef{},
		structDefs: map[string]*interp.TypeDef{},
		enumDefs:   map[string]*interp.TypeDef{},
		structSubs: map[string]map[string]*Type{},
		enumSubs:   map[string]map[string]*Type{},
	}
	// Collect extern "C" functions and statics across user crate modules.
	l.collectModuleItems(cp.Crate.Root)

	// Find `main` in root module.
	mainEnt, ok := cp.Crate.Root.Values["main"]
	if !ok {
		return nil, fmt.Errorf("mir: crate has no `main` function")
	}
	mainFn, ok := mainEnt.(*interp.FnDef)
	if !ok || mainFn.Item == nil {
		return nil, fmt.Errorf("mir: `main` is not a function")
	}
	entryName, err := l.enqueueFn(mainFn, nil, nil)
	if err != nil {
		return nil, err
	}
	l.prog.Entry = entryName

	// Drain monomorphization queue.
	for len(l.queue) > 0 {
		item := l.queue[0]
		l.queue = l.queue[1:]
		if err := l.lowerFn(item); err != nil {
			return nil, err
		}
	}
	return l.prog, nil
}

type monoWork struct {
	mangled string
	fn      *interp.FnDef
	selfTy  *Type
	tyArgs  map[string]*Type
}

type lowerer struct {
	cp         *interp.CheckedProgram
	prog       *Program
	structMap  map[string]*StructDef
	enumMap    map[string]*EnumDef
	fnMap      map[string]*Function
	externMap  map[string]*ExternFn
	staticMap  map[string]*StaticDef
	structDefs map[string]*interp.TypeDef
	enumDefs   map[string]*interp.TypeDef
	structSubs map[string]map[string]*Type
	enumSubs   map[string]map[string]*Type
	queue      []monoWork
	closureSeq int
}

func (l *lowerer) collectModuleItems(mod *interp.Module) {
	if mod == nil {
		return
	}
	for _, v := range mod.Values {
		switch d := v.(type) {
		case *interp.FnDef:
			if d.Foreign && d.Item != nil {
				l.ensureExtern(d)
			}
		case *interp.ConstDef:
			if d.Static {
				l.ensureStatic(d)
			}
		}
	}
	for _, t := range mod.Types {
		if sub, ok := t.(*interp.Module); ok && sub.Parent == mod {
			l.collectModuleItems(sub)
		}
	}
}

func (l *lowerer) ensureExtern(fn *interp.FnDef) *ExternFn {
	if ex, ok := l.externMap[fn.Name]; ok {
		return ex
	}
	ex := &ExternFn{Name: fn.Name, Ret: UnitTy}
	for _, p := range fn.Item.Sig.Params {
		if p.Type != nil {
			ex.Params = append(ex.Params, l.resolveType(p.Type, fn.Mod, nil, nil))
		}
	}
	if fn.Item.Sig.Ret != nil {
		ex.Ret = l.resolveType(fn.Item.Sig.Ret, fn.Mod, nil, nil)
	}
	l.externMap[fn.Name] = ex
	l.prog.Externs = append(l.prog.Externs, ex)
	return ex
}

func (l *lowerer) ensureStatic(cd *interp.ConstDef) *StaticDef {
	name := "gr_static_" + sanitizeIdent(cd.Mod.Path+"_"+cd.Name)
	if sd, ok := l.staticMap[name]; ok {
		return sd
	}
	ty := l.resolveType(cd.Type, cd.Mod, nil, nil)
	cv := l.evalConst(cd.Expr, cd.Mod, ty)
	sd := &StaticDef{Name: name, Type: ty, Mut: cd.Mut, InitVal: cv}
	l.staticMap[name] = sd
	l.prog.Statics = append(l.prog.Statics, sd)
	return sd
}

func (l *lowerer) evalConst(e syntax.Expr, mod *interp.Module, want *Type) ConstVal {
	if want != nil && want.IsFloat() {
		if f, ok := l.cp.EvalConstFloat(e, mod); ok {
			return ConstVal{Kind: ConstFloat, Type: want, Float: f}
		}
	}
	if want != nil && want.Kind == TyBool {
		if b, ok := l.cp.EvalConstBool(e, mod); ok {
			return ConstVal{Kind: ConstBool, Type: BoolTy, Bool: b}
		}
	}
	if want != nil && want.Kind == TyStr {
		if s, ok := l.cp.EvalConstStr(e, mod); ok {
			return ConstVal{Kind: ConstStr, Type: StrTy, Str: s}
		}
	}
	if n, ok := l.cp.EvalConstInt(e, mod); ok {
		if want == nil {
			want = I32Ty
		}
		if want.IsUnsignedInt() {
			return ConstVal{Kind: ConstUint, Type: want, Uint: uint64(n)}
		}
		return ConstVal{Kind: ConstInt, Type: want, Int: n}
	}
	if f, ok := l.cp.EvalConstFloat(e, mod); ok {
		if want == nil {
			want = F64Ty
		}
		return ConstVal{Kind: ConstFloat, Type: want, Float: f}
	}
	if s, ok := l.cp.EvalConstStr(e, mod); ok {
		return ConstVal{Kind: ConstStr, Type: StrTy, Str: s}
	}
	if b, ok := l.cp.EvalConstBool(e, mod); ok {
		return ConstVal{Kind: ConstBool, Type: BoolTy, Bool: b}
	}
	return ConstVal{Kind: ConstInt, Type: I32Ty, Int: 0}
}

// resolveType converts a syntax.Type to a concrete monomorphized mir.Type.
func (l *lowerer) resolveType(t syntax.Type, mod *interp.Module, selfTy *Type, tyArgs map[string]*Type) *Type {
	if t == nil {
		return UnitTy
	}
	switch x := t.(type) {
	case *syntax.ParenType:
		return l.resolveType(x.Elem, mod, selfTy, tyArgs)
	case *syntax.NeverType:
		return NeverTy
	case *syntax.InferType:
		return nil
	case *syntax.MacroType:
		if exp := l.cp.ExpandTypeMacro(x.Mac, mod); exp != nil {
			return l.resolveType(exp, mod, selfTy, tyArgs)
		}
		return UnitTy
	case *syntax.TupleType:
		if len(x.Elems) == 0 {
			return UnitTy
		}
		elems := make([]*Type, len(x.Elems))
		for i, e := range x.Elems {
			elems[i] = l.resolveType(e, mod, selfTy, tyArgs)
		}
		return &Type{Kind: TyTuple, Elems: elems}
	case *syntax.RefType:
		if pt, ok := x.Elem.(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == "str" {
			return StrTy
		}
		if st, ok := x.Elem.(*syntax.SliceType); ok {
			return &Type{Kind: TySlice, Elem: l.resolveType(st.Elem, mod, selfTy, tyArgs), Mut: x.Mut}
		}
		elem := l.resolveType(x.Elem, mod, selfTy, tyArgs)
		if elem != nil && elem.Kind == TyFormatter {
			return FormatterTy
		}
		return &Type{Kind: TyRef, Elem: elem, Mut: x.Mut}
	case *syntax.PtrType:
		return &Type{Kind: TyPtr, Elem: l.resolveType(x.Elem, mod, selfTy, tyArgs), Mut: x.Mut}
	case *syntax.SliceType:
		return &Type{Kind: TySlice, Elem: l.resolveType(x.Elem, mod, selfTy, tyArgs)}
	case *syntax.ArrayType:
		n, _ := l.cp.EvalConstInt(x.Len, mod)
		return &Type{Kind: TyArray, Elem: l.resolveType(x.Elem, mod, selfTy, tyArgs), Len: n}
	case *syntax.FnPtrType:
		ps := make([]*Type, len(x.Params))
		for i, p := range x.Params {
			ps[i] = l.resolveType(p, mod, selfTy, tyArgs)
		}
		ret := UnitTy
		if x.Ret != nil {
			ret = l.resolveType(x.Ret, mod, selfTy, tyArgs)
		}
		return &Type{Kind: TyFnPtr, Elems: ps, Ret: ret}
	case *syntax.DynTraitType:
		// `Box<dyn Error>` etc. represented as opaque string/error handle in vertical slice.
		return StringTy
	case *syntax.PathType:
		return l.resolvePathType(x.Path, mod, selfTy, tyArgs)
	}
	return UnitTy
}

func (l *lowerer) resolvePathType(p *syntax.Path, mod *interp.Module, selfTy *Type, tyArgs map[string]*Type) *Type {
	if p == nil || len(p.Segments) == 0 {
		return UnitTy
	}
	last := p.Segments[len(p.Segments)-1]
	name := last.Name

	if len(p.Segments) == 1 {
		if name == "Self" && selfTy != nil {
			return selfTy
		}
		if tyArgs != nil {
			if sub, ok := tyArgs[name]; ok && sub != nil {
				return sub
			}
		}
		if pt := primTypeByName(name); pt != nil {
			return pt
		}
	}

	// Collect generic type arguments on the final segment.
	var gargs []*Type
	if last.Args != nil {
		for _, a := range last.Args.Args {
			if a.Type != nil {
				gargs = append(gargs, l.resolveType(a.Type, mod, selfTy, tyArgs))
			}
		}
	}

	// Resolve entity in type namespace.
	ent := l.cp.ResolveType(p, mod)
	switch d := ent.(type) {
	case *interp.TypeAlias:
		sub := map[string]*Type{}
		for i, gp := range d.Generics {
			if i < len(gargs) {
				sub[gp] = gargs[i]
			}
		}
		return l.resolveType(d.Item.Type, d.Mod, selfTy, sub)
	case *interp.TypeDef:
		return l.instantiateTypeDef(d, gargs)
	}

	// Fallback for well-known std types by name.
	switch name {
	case "String":
		return StringTy
	case "Vec":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyVec, Elem: elem}
	case "Box":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		if elem.Kind == TyString {
			return StringTy
		}
		return &Type{Kind: TyBox, Elem: elem}
	case "Option":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyOption, Elem: elem}
	case "Result":
		okT, errT := UnitTy, StringTy
		if len(gargs) > 0 && gargs[0] != nil {
			okT = gargs[0]
		}
		if len(gargs) > 1 && gargs[1] != nil {
			errT = gargs[1]
		}
		return &Type{Kind: TyResult, Ok: okT, Err: errT}
	case "HashMap", "BTreeMap":
		kT, vT := StrTy, I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			kT = gargs[0]
		}
		if len(gargs) > 1 && gargs[1] != nil {
			vT = gargs[1]
		}
		return &Type{Kind: TyHashMap, Key: kT, Val: vT}
	case "HashSet", "BTreeSet":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyHashSet, Elem: elem}
	case "Rc", "Arc":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyRc, Elem: elem}
	case "RefCell":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyRefCell, Elem: elem}
	case "Cell":
		elem := I32Ty
		if len(gargs) > 0 && gargs[0] != nil {
			elem = gargs[0]
		}
		return &Type{Kind: TyCell, Elem: elem}
	case "Path":
		return StrTy
	case "PathBuf":
		return StringTy
	case "File":
		return FileTy
	case "BufReader":
		inner := FileTy
		if len(gargs) > 0 && gargs[0] != nil {
			inner = gargs[0]
		}
		return &Type{Kind: TyBufReader, Elem: inner}
	case "Instant":
		return InstantTy
	case "Formatter":
		return FormatterTy
	case "Error":
		return StringTy
	}
	return UnitTy
}

func primTypeByName(name string) *Type {
	switch name {
	case "bool":
		return BoolTy
	case "char":
		return CharTy
	case "i8":
		return I8Ty
	case "i16":
		return I16Ty
	case "i32":
		return I32Ty
	case "i64":
		return I64Ty
	case "i128":
		return I128Ty
	case "isize":
		return IsizeTy
	case "u8":
		return U8Ty
	case "u16":
		return U16Ty
	case "u32":
		return U32Ty
	case "u64":
		return U64Ty
	case "u128":
		return U128Ty
	case "usize":
		return UsizeTy
	case "f32":
		return F32Ty
	case "f64":
		return F64Ty
	case "str":
		return StrTy
	case "c_int":
		return I32Ty
	case "c_uint":
		return U32Ty
	case "c_long":
		return I64Ty
	case "c_ulong":
		return U64Ty
	case "c_char":
		return I8Ty
	case "c_uchar":
		return U8Ty
	case "c_void":
		return UnitTy
	case "c_double":
		return F64Ty
	case "c_float":
		return F32Ty
	}
	return nil
}

func (l *lowerer) instantiateTypeDef(d *interp.TypeDef, gargs []*Type) *Type {
	// Well-known std types map directly to MIR builtin types.
	if d.Mod != nil && d.Mod.Crate != nil && d.Mod.Crate.Name == "std" {
		switch d.Name {
		case "String":
			return StringTy
		case "Vec":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyVec, Elem: elem}
		case "Box":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			// `Box<dyn Error>` lowered as StringTy for ergonomic Result<(), Box<dyn Error>>.
			if elem.Kind == TyString {
				if len(d.Generics) == 1 && d.Name == "Box" {
					return StringTy
				}
			}
			return &Type{Kind: TyBox, Elem: elem}
		case "Option":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyOption, Elem: elem}
		case "Result":
			okT, errT := UnitTy, StringTy
			if len(gargs) > 0 && gargs[0] != nil {
				okT = gargs[0]
			}
			if len(gargs) > 1 && gargs[1] != nil {
				errT = gargs[1]
			}
			return &Type{Kind: TyResult, Ok: okT, Err: errT}
		case "HashMap", "BTreeMap":
			kT, vT := StrTy, I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				kT = gargs[0]
			}
			if len(gargs) > 1 && gargs[1] != nil {
				vT = gargs[1]
			}
			return &Type{Kind: TyHashMap, Key: kT, Val: vT}
		case "HashSet", "BTreeSet":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyHashSet, Elem: elem}
		case "Rc", "Arc":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyRc, Elem: elem}
		case "RefCell":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyRefCell, Elem: elem}
		case "Cell":
			elem := I32Ty
			if len(gargs) > 0 && gargs[0] != nil {
				elem = gargs[0]
			}
			return &Type{Kind: TyCell, Elem: elem}
		case "Path":
			return StrTy
		case "PathBuf":
			return StringTy
		case "File":
			return FileTy
		case "BufReader":
			inner := FileTy
			if len(gargs) > 0 && gargs[0] != nil {
				inner = gargs[0]
			}
			return &Type{Kind: TyBufReader, Elem: inner}
		case "Instant":
			return InstantTy
		case "Formatter":
			return FormatterTy
		case "Error":
			return StringTy
		}
	}
	if d.Kind == interp.TDPrim {
		if pt := primTypeByName(d.Name); pt != nil {
			return pt
		}
	}

	sub := map[string]*Type{}
	var suffix strings.Builder
	for i, gp := range d.Generics {
		if i < len(gargs) && gargs[i] != nil {
			sub[gp] = gargs[i]
			suffix.WriteString("__")
			suffix.WriteString(gargs[i].Mangle())
		}
	}
	mangled := "gr_ty_" + sanitizeIdent(d.Path) + suffix.String()

	switch d.Kind {
	case interp.TDStruct:
		ty := &Type{Kind: TyStruct, Name: mangled}
		if _, exists := l.structMap[mangled]; !exists {
			st := &StructDef{
				Name:  mangled,
				Rust:  d.Name,
				ReprC: hasReprC(d.Item),
				Tuple: d.SKind == syntax.TupleFields,
			}
			l.structMap[mangled] = st
			l.structDefs[mangled] = d
			l.structSubs[mangled] = sub
			for i, f := range d.Fields {
				fname := f.Name
				if fname == "" {
					fname = fmt.Sprintf("f%d", i)
				}
				st.Fields = append(st.Fields, Field{
					Name: fname,
					Type: l.resolveType(f.Type, d.Mod, ty, sub),
				})
			}
			l.prog.Structs = append(l.prog.Structs, st)
		}
		return ty
	case interp.TDEnum:
		ty := &Type{Kind: TyEnum, Name: mangled}
		if _, exists := l.enumMap[mangled]; !exists {
			en := &EnumDef{
				Name:  mangled,
				Rust:  d.Name,
				ReprC: hasReprC(d.Item),
			}
			l.enumMap[mangled] = en
			l.enumDefs[mangled] = d
			l.enumSubs[mangled] = sub
			for _, v := range d.Variants {
				ev := EnumVariant{
					Name:  v.Name,
					Disc:  v.Disc,
					Tuple: v.Kind == syntax.TupleFields,
				}
				for i, f := range v.Fields {
					fname := f.Name
					if fname == "" {
						fname = fmt.Sprintf("f%d", i)
					}
					ev.Fields = append(ev.Fields, Field{
						Name: fname,
						Type: l.resolveType(f.Type, d.Mod, ty, sub),
					})
				}
				en.Variants = append(en.Variants, ev)
			}
			l.prog.Enums = append(l.prog.Enums, en)
		}
		return ty
	}
	return UnitTy
}

func hasReprC(it syntax.Item) bool {
	var attrs []syntax.Attr
	switch x := it.(type) {
	case *syntax.StructItem:
		attrs = x.Attrs
	case *syntax.EnumItem:
		attrs = x.Attrs
	}
	for _, a := range attrs {
		if a.Path == "repr" {
			for _, tok := range a.Tokens {
				if tok.Text == "C" {
					return true
				}
			}
		}
	}
	return false
}

func (l *lowerer) mangleFn(fn *interp.FnDef, selfTy *Type, tyArgs map[string]*Type) string {
	var b strings.Builder
	b.WriteString("gr_fn_")
	if fn.Impl != nil && selfTy != nil {
		b.WriteString(selfTy.Mangle())
		b.WriteString("__")
		if fn.Impl.Trait != nil {
			b.WriteString(sanitizeIdent(fn.Impl.Trait.Name))
			b.WriteString("__")
		}
	} else if fn.Mod != nil && fn.Mod.Path != "" && fn.Mod.Path != "crate" {
		b.WriteString(sanitizeIdent(fn.Mod.Path))
		b.WriteString("__")
	}
	b.WriteString(sanitizeIdent(fn.Name))
	if fn.Item != nil {
		for _, gp := range fn.Item.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				if t, ok := tyArgs[gp.Name]; ok && t != nil {
					b.WriteString("__")
					b.WriteString(t.Mangle())
				}
			}
		}
	}
	return b.String()
}

func (l *lowerer) enqueueFn(fn *interp.FnDef, selfTy *Type, tyArgs map[string]*Type) (string, error) {
	mangled := l.mangleFn(fn, selfTy, tyArgs)
	if _, exists := l.fnMap[mangled]; exists {
		return mangled, nil
	}
	// Create function skeleton so recursive calls see its signature immediately.
	mfn := &Function{
		Name: mangled,
		Rust: fn.Name,
	}
	if fn.Item != nil {
		for _, a := range fn.Item.Attrs {
			if a.Path == "no_mangle" {
				mfn.ExportC = true
			}
		}
	}
	retTy := UnitTy
	if fn.Item != nil && fn.Item.Sig.Ret != nil {
		retTy = l.resolveType(fn.Item.Sig.Ret, fn.Mod, selfTy, tyArgs)
	}
	mfn.RetType = retTy
	// Local 0 is always the return place.
	mfn.Locals = append(mfn.Locals, Local{ID: 0, Name: "_ret", Type: retTy, Mut: true})

	// Self parameter (if method).
	if fn.Item != nil && fn.Item.Sig.SelfParam != nil {
		sp := fn.Item.Sig.SelfParam
		st := selfTy
		if sp.Ref {
			st = &Type{Kind: TyRef, Elem: selfTy, Mut: sp.Mut}
		} else if sp.Type != nil {
			st = l.resolveType(sp.Type, fn.Mod, selfTy, tyArgs)
		}
		id := LocalID(len(mfn.Locals))
		mfn.Locals = append(mfn.Locals, Local{ID: id, Name: "self", Type: st, Mut: sp.Mut})
		mfn.Params = append(mfn.Params, id)
	}
	// Regular parameters.
	if fn.Item != nil {
		for i, p := range fn.Item.Sig.Params {
			pt := l.resolveType(p.Type, fn.Mod, selfTy, tyArgs)
			pname := fmt.Sprintf("arg%d", i)
			isMut := false
			if ip, ok := p.Pat.(*syntax.IdentPat); ok {
				pname = ip.Name
				isMut = ip.Mut
			}
			id := LocalID(len(mfn.Locals))
			mfn.Locals = append(mfn.Locals, Local{ID: id, Name: pname, Type: pt, Mut: isMut})
			mfn.Params = append(mfn.Params, id)
		}
	}

	l.fnMap[mangled] = mfn
	l.prog.Functions = append(l.prog.Functions, mfn)
	l.queue = append(l.queue, monoWork{
		mangled: mangled,
		fn:      fn,
		selfTy:  selfTy,
		tyArgs:  tyArgs,
	})
	return mangled, nil
}

// lookupMethod finds an inherent or trait method `name` on concrete receiver type recvTy.
func (l *lowerer) lookupMethod(recvTy *Type, name string) (*interp.FnDef, *Type, map[string]*Type) {
	base := recvTy
	for base != nil && (base.Kind == TyRef || base.Kind == TyBox || base.Kind == TyRc) {
		base = base.Elem
	}
	if base == nil {
		return nil, nil, nil
	}
	var td *interp.TypeDef
	var sub map[string]*Type
	switch base.Kind {
	case TyStruct:
		td = l.structDefs[base.Name]
		sub = l.structSubs[base.Name]
	case TyEnum:
		td = l.enumDefs[base.Name]
		sub = l.enumSubs[base.Name]
	}
	if td != nil {
		// Prefer inherent impls first.
		for _, im := range td.Impls {
			if im.Trait == nil {
				if fn, ok := im.Fns[name]; ok {
					return fn, base, copyTyMap(sub)
				}
			}
		}
		// Then trait impls (including default trait methods!).
		for _, im := range td.Impls {
			if im.Trait != nil {
				if fn, ok := im.Fns[name]; ok {
					return fn, base, copyTyMap(sub)
				}
				if tf, ok := im.Trait.Fns[name]; ok && tf.Item != nil && tf.Item.Body != nil {
					return tf, base, copyTyMap(sub)
				}
			}
		}
	}
	// Check primitive / user-defined trait impls in crate root (e.g. `impl FromBytes for f32`, `impl Trait for String`).
	if fn, st := l.lookupTraitImplInMod(l.cp.Crate.Root, base, name); fn != nil {
		return fn, st, nil
	}
	return nil, nil, nil
}

func (l *lowerer) lookupTraitImplInMod(mod *interp.Module, target *Type, methodName string) (*interp.FnDef, *Type) {
	if mod == nil {
		return nil, nil
	}
	for _, t := range mod.Types {
		if tr, ok := t.(*interp.TraitDef); ok {
			for _, im := range tr.Impls {
				st := l.resolveType(im.SelfAST, im.Mod, nil, nil)
				if !TypeEq(st, target) {
					continue
				}
				if fn, ok := im.Fns[methodName]; ok {
					return fn, st
				}
				if tf, ok := tr.Fns[methodName]; ok && tf.Item != nil && tf.Item.Body != nil {
					return tf, st
				}
			}
		}
		if sub, ok := t.(*interp.Module); ok && sub.Parent == mod {
			if fn, st := l.lookupTraitImplInMod(sub, target, methodName); fn != nil {
				return fn, st
			}
		}
	}
	return nil, nil
}

// lookupDisplayImpl finds `impl fmt::Display for ty`.
func (l *lowerer) lookupDisplayImpl(ty *Type) (*interp.FnDef, *Type, map[string]*Type) {
	base := ty
	for base != nil && base.Kind == TyRef {
		base = base.Elem
	}
	if base == nil {
		return nil, nil, nil
	}
	var td *interp.TypeDef
	var sub map[string]*Type
	switch base.Kind {
	case TyStruct:
		td = l.structDefs[base.Name]
		sub = l.structSubs[base.Name]
	case TyEnum:
		td = l.enumDefs[base.Name]
		sub = l.enumSubs[base.Name]
	}
	if td != nil {
		for _, im := range td.Impls {
			if im.Trait != nil && im.Trait.Name == "Display" {
				if fn, ok := im.Fns["fmt"]; ok {
					return fn, base, copyTyMap(sub)
				}
			}
		}
	}
	return nil, nil, nil
}

func copyTyMap(m map[string]*Type) map[string]*Type {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]*Type, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Std math constants (std::f64::consts::PI, etc.)
func stdConstFloat(p *syntax.Path) (float64, *Type, bool) {
	if p == nil || len(p.Segments) < 2 {
		return 0, nil, false
	}
	last := p.Segments[len(p.Segments)-1].Name
	var ty *Type
	for _, s := range p.Segments {
		if s.Name == "f32" {
			ty = F32Ty
		} else if s.Name == "f64" {
			ty = F64Ty
		}
	}
	if ty == nil {
		return 0, nil, false
	}
	switch last {
	case "PI":
		return math.Pi, ty, true
	case "E":
		return math.E, ty, true
	case "TAU":
		return 2 * math.Pi, ty, true
	case "FRAC_PI_2":
		return math.Pi / 2, ty, true
	case "FRAC_PI_4":
		return math.Pi / 4, ty, true
	case "SQRT_2":
		return math.Sqrt2, ty, true
	case "LN_2":
		return math.Ln2, ty, true
	case "LN_10":
		return math.Ln10, ty, true
	case "INFINITY":
		return math.Inf(1), ty, true
	case "NEG_INFINITY":
		return math.Inf(-1), ty, true
	case "NAN":
		return math.NaN(), ty, true
	case "MAX":
		if ty.Kind == TyF32 {
			return math.MaxFloat32, ty, true
		}
		return math.MaxFloat64, ty, true
	case "MIN":
		if ty.Kind == TyF32 {
			return -math.MaxFloat32, ty, true
		}
		return -math.MaxFloat64, ty, true
	case "EPSILON":
		if ty.Kind == TyF32 {
			return 1.1920929e-7, ty, true
		}
		return 2.220446049250313e-16, ty, true
	}
	return 0, nil, false
}
