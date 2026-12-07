package interp

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// checkNoncodeBorrowRound3Extra runs Wave 7 Round 3 static checks covering
// structural, async, visibility, shadowing, borrow/move, and remaining noncode
// diagnostics.
func (ck *checker) checkNoncodeBorrowRound3Extra(f *syntax.File) {
	if f == nil {
		return
	}
	ck.r3CheckSelfValueScope(f)
	if ck.in.g.syntaxErrs > 0 {
		return
	}
	idx := buildNCCrateIndex(ck, f)
	ck.r3CheckSelfParamTypes(f, idx)
	ck.r3CheckPrivateInPublicAssocType(f)
	ck.r3CheckLifetimeShadowing(f)
	ck.r3CheckReturnOutsideFn(f)
	ck.r3CheckElidedMainE0601(f)
	ck.r3CheckAwaitOutsideAsync(f)
	ck.r3CheckAsyncRecursion(f, idx)
	ck.r3CheckWhileUninitE0381(f)
	ck.r3CheckDropMoveE0509(f, idx)
	ck.r3CheckImmutAssignE0594(f, idx)
	ck.r3CheckMoveExtraE0382(f, idx)
	// Phase 2A: non-lifetime noncode rules (macro/parser/attr/lint/misc)
	ck.r3CheckFnLimitsAndVarargs(f)
	ck.r3CheckAttrMacroScopeAndShape(f, idx)
	ck.r3CheckMacroContextsAndItems(f)
	ck.r3CheckNoncodeLintsExtra(f, idx)
	ck.r3CheckPrivateInferredType(f)
	// Phase 2B: E0597, E0521, and noncode lifetime/HRTB/type-outlives rules
	ck.r3CheckDropckAndLifetimeE0597(f, idx)
	ck.r3CheckEscapingDataE0521(f, idx)
	ck.r3CheckNoncodeLifetimesAndHRTB(f, idx)
}

// ---------------------------------------------------------------------------
// Shared expanded-AST helpers

func (ck *checker) r3ExpandedItems(items []syntax.Item) []syntax.Item {
	var out []syntax.Item
	seen := map[*syntax.MacroCall]bool{}
	var expand func(list []syntax.Item)
	expand = func(list []syntax.Item) {
		for _, it := range list {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			out = append(out, it)
			if mi, ok := it.(*syntax.MacroItem); ok && mi.Mac != nil && !seen[mi.Mac] {
				seen[mi.Mac] = true
				if cached, ok := ck.in.g.macroCache[mi.Mac].([]syntax.Item); ok {
					expand(cached)
				}
			}
		}
	}
	expand(items)
	return out
}

func (ck *checker) r3WalkExpanded(root any, fn func(any) bool) {
	seenMac := map[*syntax.MacroCall]bool{}
	var walk func(n any)
	walk = func(n any) {
		if n == nil {
			return
		}
		visitSyntax(n, func(node any) bool {
			if !fn(node) {
				return false
			}
			switch m := node.(type) {
			case *syntax.MacroItem:
				if m.Mac != nil && !seenMac[m.Mac] {
					seenMac[m.Mac] = true
					if cached, ok := ck.in.g.macroCache[m.Mac].([]syntax.Item); ok {
						for _, ci := range cached {
							if ck.in.cfgAttrs(itemAttrs(ci)) {
								walk(ci)
							}
						}
					}
				}
			case *syntax.MacroStmt:
				if m.Mac != nil && !seenMac[m.Mac] {
					seenMac[m.Mac] = true
					if ex, ok := ck.in.g.macroCache[m.Mac].(stmtExpansion); ok {
						if ex.expr != nil {
							walk(ex.expr)
						}
						for _, st := range ex.stmts {
							walk(st)
						}
					}
				}
			case *syntax.MacroExpr:
				if m.Mac != nil && !seenMac[m.Mac] {
					seenMac[m.Mac] = true
					if ex, ok := ck.in.g.macroCache[m.Mac].(syntax.Expr); ok && ex != nil {
						walk(ex)
					}
				}
			case *syntax.MacroType:
				if m.Mac != nil && !seenMac[m.Mac] {
					seenMac[m.Mac] = true
					if ty, ok := ck.in.g.macroCache[m.Mac].(syntax.Type); ok && ty != nil {
						walk(ty)
					}
				}
			}
			return true
		})
	}
	walk(root)
}

func r3HasFeature(f *syntax.File, name string) bool {
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "feature" {
			for _, tok := range a.Tokens {
				if tok.Kind == syntax.Ident && tok.Text == name {
					return true
				}
			}
		}
	}
	return false
}

func r3StripParensType(t syntax.Type) syntax.Type {
	for {
		if pt, ok := t.(*syntax.ParenType); ok {
			t = pt.Elem
			continue
		}
		return t
	}
}

func r3UnparenExpr(e syntax.Expr) syntax.Expr {
	for {
		if pe, ok := e.(*syntax.ParenExpr); ok {
			e = pe.X
			continue
		}
		return e
	}
}

func r3LastSegName(p *syntax.Path) string {
	if p == nil || len(p.Segments) == 0 {
		return ""
	}
	return p.Segments[len(p.Segments)-1].Name
}

func r3TypePos(t syntax.Type, fallback syntax.Pos) syntax.Pos {
	switch x := t.(type) {
	case *syntax.PathType:
		if x.Path != nil && x.Path.Pos.Line > 0 {
			return x.Path.Pos
		}
	case *syntax.RefType:
		if x.Pos.Line > 0 {
			return x.Pos
		}
	case *syntax.PtrType:
		if x.Pos.Line > 0 {
			return x.Pos
		}
	case *syntax.ParenType:
		if x.Pos.Line > 0 {
			return x.Pos
		}
	case *syntax.TupleType:
		if x.Pos.Line > 0 {
			return x.Pos
		}
	case *syntax.SliceType:
		if x.Pos.Line > 0 {
			return x.Pos
		}
	case *syntax.ArrayType:
		if x.Pos.Line > 0 {
			return x.Pos
		}
	case *syntax.FnPtrType:
		if x.Pos.Line > 0 {
			return x.Pos
		}
	}
	return fallback
}

// ---------------------------------------------------------------------------
// 1. E0307: invalid `self` parameter type

var r3KnownNonReceiverStd = map[string]bool{
	"Cell": true, "RefCell": true, "UnsafeCell": true, "OnceCell": true,
	"Mutex": true, "RwLock": true, "Option": true, "Result": true,
	"Vec": true, "String": true, "ManuallyDrop": true, "MaybeUninit": true,
	"NonNull": true, "PhantomData": true, "Cow": true, "Weak": true,
	"Boxed": false,
}

var r3PrimTypes = map[string]bool{
	"i8": true, "i16": true, "i32": true, "i64": true, "i128": true, "isize": true,
	"u8": true, "u16": true, "u32": true, "u64": true, "u128": true, "usize": true,
	"f32": true, "f64": true, "bool": true, "char": true, "str": true,
}

func (ck *checker) r3CheckSelfParamTypes(f *syntax.File, idx *ncCrateIndex) {
	if r3HasFeature(f, "arbitrary_self_types") ||
		r3HasFeature(f, "arbitrary_self_types_pointers") ||
		r3HasFeature(f, "receiver_trait") {
		return
	}
	// Collect local concrete types so we recognize them definitively.
	localAdts := map[string]bool{}
	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.StructItem:
			if ck.in.cfgAttrs(x.Attrs) {
				localAdts[x.Name] = true
			}
		case *syntax.EnumItem:
			if ck.in.cfgAttrs(x.Attrs) {
				localAdts[x.Name] = true
			}
		}
		return true
	})

	// Check if any error was already recorded on a given line (e.g. E0658 arbitrary_self_types).
	hasErrOnLine := func(line int32) bool {
		for _, e := range ck.errs {
			if e.Pos.Line == line {
				return true
			}
		}
		return false
	}

	isValidReceiver := func(t syntax.Type, implSelfName string, tyParams map[string]bool) bool {
		// Peel valid receiver wrappers recursively: &, &mut, Pin<...>, Box<...>, Rc<...>, Arc<...>.
		var check func(ty syntax.Type, depth int) (valid bool, definite bool)
		check = func(ty syntax.Type, depth int) (bool, bool) {
			if depth > 10 || ty == nil {
				return true, false
			}
			ty = ncResolveAlias(r3StripParensType(ty), idx, 0)
			ty = r3StripParensType(ty)
			switch x := ty.(type) {
			case *syntax.RefType:
				return check(x.Elem, depth+1)
			case *syntax.PathType:
				if x.Path == nil || len(x.Path.Segments) == 0 {
					return true, false
				}
				last := x.Path.Segments[len(x.Path.Segments)-1]
				name := last.Name
				if name == "Self" {
					return true, true
				}
				if implSelfName != "" && name == implSelfName {
					return true, true
				}
				if name == "Box" || name == "Rc" || name == "Arc" || name == "Pin" {
					if last.Args != nil && len(last.Args.Args) >= 1 && last.Args.Args[0].Type != nil {
						return check(last.Args.Args[0].Type, depth+1)
					}
					return true, false
				}
				// A local struct wrapping `Self` (e.g. `MyPtr<Self>`) is E0658 arbitrary_self_types, not E0307.
				if localAdts[name] && last.Args != nil {
					for _, ga := range last.Args.Args {
						if ga.Type != nil {
							if pt, ok := r3StripParensType(ga.Type).(*syntax.PathType); ok && r3LastSegName(pt.Path) == "Self" {
								return true, false
							}
						}
					}
				}
				if tyParams[name] || r3KnownNonReceiverStd[name] || localAdts[name] || r3PrimTypes[name] {
					return false, true
				}
				return true, false
			case *syntax.TupleType:
				if implSelfName == "()" && len(x.Elems) == 0 {
					return true, true
				}
				return false, true
			case *syntax.SliceType, *syntax.ArrayType, *syntax.FnPtrType, *syntax.NeverType:
				return false, true
			}
			return true, false
		}
		valid, definite := check(t, 0)
		return valid || !definite
	}

	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					walk(x.Items)
				}
			case *syntax.TraitItem:
				tp := map[string]bool{}
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						tp[gp.Name] = true
					}
				}
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					fn, ok := sub.(*syntax.FnItem)
					if !ok || fn.Sig.SelfParam == nil || fn.Sig.SelfParam.Type == nil {
						continue
					}
					ftp := map[string]bool{}
					for k := range tp {
						ftp[k] = true
					}
					for _, gp := range fn.Sig.Generics.Params {
						if gp.Kind == syntax.TypeParam {
							ftp[gp.Name] = true
						}
					}
					if !hasErrOnLine(fn.Sig.SelfParam.Pos.Line) && !isValidReceiver(fn.Sig.SelfParam.Type, "", ftp) {
						ck.errorf(r3TypePos(fn.Sig.SelfParam.Type, fn.Sig.SelfParam.Pos), "E0307", "invalid `self` parameter type")
					}
				}
			case *syntax.ImplItem:
				implSelfNames := map[string]bool{}
				if st := r3StripParensType(x.SelfTy); st != nil {
					switch s := st.(type) {
					case *syntax.PathType:
						implSelfNames[r3LastSegName(s.Path)] = true
					case *syntax.TupleType:
						if len(s.Elems) == 0 {
							implSelfNames["()"] = true
						}
					}
					if res := r3StripParensType(ncResolveAlias(st, idx, 0)); res != nil {
						if pt, ok := res.(*syntax.PathType); ok {
							implSelfNames[r3LastSegName(pt.Path)] = true
						}
					}
				}
				tp := map[string]bool{}
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						tp[gp.Name] = true
					}
				}
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					fn, ok := sub.(*syntax.FnItem)
					if !ok || fn.Sig.SelfParam == nil || fn.Sig.SelfParam.Type == nil {
						continue
					}
					ftp := map[string]bool{}
					for k := range tp {
						ftp[k] = true
					}
					for _, gp := range fn.Sig.Generics.Params {
						if gp.Kind == syntax.TypeParam {
							ftp[gp.Name] = true
						}
					}
					// If SelfTy itself is a type parameter (blanket impl `impl<T> ... for T`),
					// then T IS the Self type!
					for nm := range implSelfNames {
						delete(ftp, nm)
					}
					valid := false
					if len(implSelfNames) == 0 {
						valid = isValidReceiver(fn.Sig.SelfParam.Type, "", ftp)
					} else {
						for nm := range implSelfNames {
							if isValidReceiver(fn.Sig.SelfParam.Type, nm, ftp) {
								valid = true
								break
							}
						}
					}
					if !hasErrOnLine(fn.Sig.SelfParam.Pos.Line) && !valid {
						ck.errorf(r3TypePos(fn.Sig.SelfParam.Type, fn.Sig.SelfParam.Pos), "E0307", "invalid `self` parameter type")
					}
				}
			}
		}
	}
	walk(f.Items)
}

// ---------------------------------------------------------------------------
// 2. E0424: `self` keyword outside method with `self`, `let self`, hygienic `self`

func (ck *checker) r3CheckSelfValueScope(f *syntax.File) {
	checkPatNoSelf := func(p syntax.Pat) {
		visitSyntax(p, func(n any) bool {
			if ip, ok := n.(*syntax.IdentPat); ok && ip.Name == "self" {
				ck.errorf(ip.Pos, "E0424", "expected unit struct, unit variant or constant, found local variable `self`")
			}
			return true
		})
	}

	var walkExpr func(e syntax.Expr, hasSelf bool, selfPos syntax.Pos, fnFromMacro bool)
	var walkBlock func(b *syntax.BlockExpr, hasSelf bool, selfPos syntax.Pos, fnFromMacro bool)
	var walkItems func(items []syntax.Item, fromMacro bool)
	macroDepth := 0

	walkBlock = func(b *syntax.BlockExpr, hasSelf bool, selfPos syntax.Pos, fnFromMacro bool) {
		if b == nil {
			return
		}
		for _, st := range b.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				checkPatNoSelf(s.Pat)
				if s.Init != nil {
					walkExpr(s.Init, hasSelf, selfPos, fnFromMacro)
				}
				if s.Else != nil {
					walkBlock(s.Else, hasSelf, selfPos, fnFromMacro)
				}
			case *syntax.ExprStmt:
				walkExpr(s.Expr, hasSelf, selfPos, fnFromMacro)
			case *syntax.ItemStmt:
				walkItems([]syntax.Item{s.Item}, fnFromMacro || macroDepth > 0)
			case *syntax.MacroStmt:
				if s.Mac != nil {
					if ex, ok := ck.in.g.macroCache[s.Mac].(stmtExpansion); ok {
						macroDepth++
						if ex.expr != nil {
							walkExpr(ex.expr, hasSelf, selfPos, fnFromMacro)
						}
						for _, es := range ex.stmts {
							switch sub := es.(type) {
							case *syntax.LetStmt:
								checkPatNoSelf(sub.Pat)
								if sub.Init != nil {
									walkExpr(sub.Init, hasSelf, selfPos, fnFromMacro)
								}
							case *syntax.ExprStmt:
								walkExpr(sub.Expr, hasSelf, selfPos, fnFromMacro)
							case *syntax.ItemStmt:
								walkItems([]syntax.Item{sub.Item}, true)
							}
						}
						macroDepth--
					}
				}
			}
		}
	}

	walkExpr = func(e syntax.Expr, hasSelf bool, selfPos syntax.Pos, fnFromMacro bool) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *syntax.PathExpr:
			if x.Path != nil && !x.Path.Global && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "self" {
				seg := x.Path.Segments[0]
				alreadyErr := false
				for _, er := range ck.errs {
					if er.Pos == seg.Pos {
						alreadyErr = true
						break
					}
				}
				if alreadyErr {
					return
				}
				if !hasSelf {
					ck.errorf(seg.Pos, "E0424", "cannot find value `self` in this scope")
				} else if !fnFromMacro && seg.Mark != 0 && ck.moduleMacroMark(seg.Mark) {
					// `self` introduced by a module-level macro inside a non-macro method:
					// hygiene prevents seeing the method's `self` parameter!
					ck.errorf(seg.Pos, "E0424", "cannot find value `self` in this scope")
				}
			}
		case *syntax.MacroExpr:
			if x.Mac != nil {
				if ex, ok := ck.in.g.macroCache[x.Mac].(syntax.Expr); ok && ex != nil {
					macroDepth++
					walkExpr(ex, hasSelf, selfPos, fnFromMacro)
					macroDepth--
				}
			}
		case *syntax.BlockExpr:
			walkBlock(x, hasSelf, selfPos, fnFromMacro)
		case *syntax.IfExpr:
			walkExpr(x.Cond, hasSelf, selfPos, fnFromMacro)
			walkBlock(x.Then, hasSelf, selfPos, fnFromMacro)
			walkExpr(x.Else, hasSelf, selfPos, fnFromMacro)
		case *syntax.LetExpr:
			checkPatNoSelf(x.Pat)
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.WhileExpr:
			walkExpr(x.Cond, hasSelf, selfPos, fnFromMacro)
			walkBlock(x.Body, hasSelf, selfPos, fnFromMacro)
		case *syntax.LoopExpr:
			walkBlock(x.Body, hasSelf, selfPos, fnFromMacro)
		case *syntax.ForExpr:
			checkPatNoSelf(x.Pat)
			walkExpr(x.Iter, hasSelf, selfPos, fnFromMacro)
			walkBlock(x.Body, hasSelf, selfPos, fnFromMacro)
		case *syntax.MatchExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
			for _, a := range x.Arms {
				checkPatNoSelf(a.Pat)
				walkExpr(a.Guard, hasSelf, selfPos, fnFromMacro)
				walkExpr(a.Body, hasSelf, selfPos, fnFromMacro)
			}
		case *syntax.ClosureExpr:
			for _, p := range x.Params {
				checkPatNoSelf(p.Pat)
			}
			walkExpr(x.Body, hasSelf, selfPos, fnFromMacro)
		case *syntax.CallExpr:
			walkExpr(x.Fn, hasSelf, selfPos, fnFromMacro)
			for _, a := range x.Args {
				walkExpr(a, hasSelf, selfPos, fnFromMacro)
			}
		case *syntax.MethodCallExpr:
			walkExpr(x.Recv, hasSelf, selfPos, fnFromMacro)
			for _, a := range x.Args {
				walkExpr(a, hasSelf, selfPos, fnFromMacro)
			}
		case *syntax.FieldExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.IndexExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
			walkExpr(x.Index, hasSelf, selfPos, fnFromMacro)
		case *syntax.UnaryExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.RefExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.BinaryExpr:
			walkExpr(x.L, hasSelf, selfPos, fnFromMacro)
			walkExpr(x.R, hasSelf, selfPos, fnFromMacro)
		case *syntax.AssignExpr:
			walkExpr(x.L, hasSelf, selfPos, fnFromMacro)
			walkExpr(x.R, hasSelf, selfPos, fnFromMacro)
		case *syntax.CastExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.TryExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.AwaitExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.ReturnExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.BreakExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.ParenExpr:
			walkExpr(x.X, hasSelf, selfPos, fnFromMacro)
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				walkExpr(el, hasSelf, selfPos, fnFromMacro)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				walkExpr(el, hasSelf, selfPos, fnFromMacro)
			}
		case *syntax.ArrayRepeatExpr:
			walkExpr(x.Elem, hasSelf, selfPos, fnFromMacro)
			walkExpr(x.Len, hasSelf, selfPos, fnFromMacro)
		case *syntax.StructExpr:
			for _, fi := range x.Fields {
				walkExpr(fi.Value, hasSelf, selfPos, fnFromMacro)
			}
			walkExpr(x.Base, hasSelf, selfPos, fnFromMacro)
		case *syntax.RangeExpr:
			walkExpr(x.Lo, hasSelf, selfPos, fnFromMacro)
			walkExpr(x.Hi, hasSelf, selfPos, fnFromMacro)
		case *syntax.FormatArgsExpr:
			for _, a := range x.Args {
				walkExpr(a, hasSelf, selfPos, fnFromMacro)
			}
		}
	}

	walkItems = func(items []syntax.Item, fromMacro bool) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.FnItem:
				for _, p := range x.Sig.Params {
					checkPatNoSelf(p.Pat)
				}
				hasSelf := x.Sig.SelfParam != nil
				var sp syntax.Pos
				if hasSelf {
					sp = x.Sig.SelfParam.Pos
				}
				walkBlock(x.Body, hasSelf, sp, fromMacro)
			case *syntax.ConstItem:
				walkExpr(x.Value, false, syntax.Pos{}, fromMacro)
			case *syntax.StaticItem:
				walkExpr(x.Value, false, syntax.Pos{}, fromMacro)
			case *syntax.ModItem:
				if x.Inline {
					walkItems(x.Items, fromMacro)
				}
			case *syntax.TraitItem:
				walkItems(x.Items, fromMacro)
			case *syntax.ImplItem:
				walkItems(x.Items, fromMacro)
			case *syntax.MacroItem:
				if x.Mac != nil {
					if cached, ok := ck.in.g.macroCache[x.Mac].([]syntax.Item); ok {
						walkItems(cached, true)
					}
				}
			}
		}
	}
	walkItems(f.Items, false)
}

// ---------------------------------------------------------------------------
// 3. E0446: private type or trait in public interface (associated type RHS)

type r3VisScope struct {
	global bool   // unrestricted `pub` or primitive/std
	mod    string // module path where visible ("", "m", "a::b")
}

func r3VisFromDecl(v syntax.Vis, defMod string) r3VisScope {
	if !v.Pub {
		return r3VisScope{mod: defMod}
	}
	switch v.Scope {
	case "":
		return r3VisScope{global: true}
	case "crate":
		return r3VisScope{mod: ""}
	case "self":
		return r3VisScope{mod: defMod}
	case "super":
		if idx := strings.LastIndex(defMod, "::"); idx >= 0 {
			return r3VisScope{mod: defMod[:idx]}
		}
		return r3VisScope{mod: ""}
	default:
		// `pub(in ...)`
		s := strings.TrimPrefix(v.Scope, "in ")
		s = strings.TrimPrefix(s, "crate::")
		if s == "crate" || s == "" {
			return r3VisScope{mod: ""}
		}
		return r3VisScope{mod: s}
	}
}

func r3IsStrictAncestor(anc, desc string) bool {
	if anc == desc {
		return false
	}
	if anc == "" {
		return desc != ""
	}
	return strings.HasPrefix(desc, anc+"::")
}

func r3VisStrictlyWider(a, b r3VisScope) bool {
	if a.global {
		return !b.global
	}
	if b.global {
		return false
	}
	return r3IsStrictAncestor(a.mod, b.mod)
}

func r3MinVis(a, b r3VisScope) r3VisScope {
	if a.global {
		return b
	}
	if b.global {
		return a
	}
	if a.mod == b.mod {
		return a
	}
	if r3IsStrictAncestor(a.mod, b.mod) {
		return b
	}
	if r3IsStrictAncestor(b.mod, a.mod) {
		return a
	}
	return a
}

type r3TypeDecl struct {
	vis   r3VisScope
	isTr  bool
	alias syntax.Type // non-nil for type aliases
	mod   string
}

func (ck *checker) r3CheckPrivateInPublicAssocType(f *syntax.File) {
	// Index nominal types, traits, and type aliases by full module-qualified path.
	decls := map[string]r3TypeDecl{}
	modUses := map[string]map[string]string{} // modPath -> localName -> targetQualPath
	modGlobUses := map[string][]string{}      // modPath -> list of glob-imported module paths

	resolveModRel := func(curMod string, segs []string) string {
		if len(segs) == 0 {
			return ""
		}
		base := curMod
		i := 0
		if segs[0] == "" || segs[0] == "crate" {
			base = ""
			i = 1
		} else if segs[0] == "self" {
			i = 1
		} else if segs[0] == "super" {
			for i < len(segs) && segs[i] == "super" {
				if idx := strings.LastIndex(base, "::"); idx >= 0 {
					base = base[:idx]
				} else {
					base = ""
				}
				i++
			}
		} else {
			// Relative path from root or current mod; join with curMod if curMod != ""
			// unless it's a crate-root std/core path.
			if segs[0] == "std" || segs[0] == "core" || segs[0] == "alloc" {
				return strings.Join(segs, "::")
			}
		}
		rest := strings.Join(segs[i:], "::")
		if base == "" {
			return rest
		}
		if rest == "" {
			return base
		}
		return base + "::" + rest
	}

	var collectUses func(curMod string, prefix []string, t *syntax.UseTree)
	collectUses = func(curMod string, prefix []string, t *syntax.UseTree) {
		if t == nil {
			return
		}
		full := append(append([]string{}, prefix...), t.Path...)
		if t.Glob {
			target := resolveModRel(curMod, full)
			modGlobUses[curMod] = append(modGlobUses[curMod], target)
			return
		}
		if len(t.Children) > 0 {
			for _, ch := range t.Children {
				collectUses(curMod, full, ch)
			}
			return
		}
		if len(full) == 0 {
			return
		}
		local := full[len(full)-1]
		if t.Rename != "" {
			local = t.Rename
		}
		if local == "_" || local == "self" {
			return
		}
		if modUses[curMod] == nil {
			modUses[curMod] = map[string]string{}
		}
		modUses[curMod][local] = resolveModRel(curMod, full)
	}

	var collect func(items []syntax.Item, curMod string)
	collect = func(items []syntax.Item, curMod string) {
		qual := func(name string) string {
			if curMod == "" {
				return name
			}
			return curMod + "::" + name
		}
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.StructItem:
				decls[qual(x.Name)] = r3TypeDecl{vis: r3VisFromDecl(x.Vis, curMod), mod: curMod}
			case *syntax.EnumItem:
				decls[qual(x.Name)] = r3TypeDecl{vis: r3VisFromDecl(x.Vis, curMod), mod: curMod}
			case *syntax.TraitItem:
				decls[qual(x.Name)] = r3TypeDecl{vis: r3VisFromDecl(x.Vis, curMod), isTr: true, mod: curMod}
			case *syntax.TypeAliasItem:
				decls[qual(x.Name)] = r3TypeDecl{vis: r3VisFromDecl(x.Vis, curMod), alias: x.Type, mod: curMod}
			case *syntax.UseItem:
				collectUses(curMod, nil, x.Tree)
			case *syntax.ModItem:
				if x.Inline {
					collect(x.Items, qual(x.Name))
				}
			}
		}
	}
	collect(f.Items, "")

	resolvePath := func(p *syntax.Path, curMod string) (r3TypeDecl, bool) {
		if p == nil || len(p.Segments) == 0 {
			return r3TypeDecl{}, false
		}
		segs := make([]string, len(p.Segments))
		for i, s := range p.Segments {
			segs[i] = s.Name
		}
		if p.Global {
			segs = append([]string{""}, segs...)
		}
		// 1. Direct qualified resolution (crate::, super::, self::, or curMod::...)
		cand := resolveModRel(curMod, segs)
		if d, ok := decls[cand]; ok {
			return d, true
		}
		// 2. Single-segment: check current module, imports, glob imports, crate root
		if len(segs) == 1 {
			name := segs[0]
			if curMod != "" {
				if d, ok := decls[curMod+"::"+name]; ok {
					return d, true
				}
			}
			if u, ok := modUses[curMod][name]; ok {
				if d, ok := decls[u]; ok {
					return d, true
				}
			}
			for _, gmod := range modGlobUses[curMod] {
				key := name
				if gmod != "" {
					key = gmod + "::" + name
				}
				if d, ok := decls[key]; ok {
					return d, true
				}
			}
			if d, ok := decls[name]; ok {
				return d, true
			}
		} else {
			// Multi-segment like `m::Leak` from root or imported mod
			joined := strings.Join(segs, "::")
			if d, ok := decls[joined]; ok {
				return d, true
			}
			if curMod != "" {
				if d, ok := decls[curMod+"::"+joined]; ok {
					return d, true
				}
			}
			if u, ok := modUses[curMod][segs[0]]; ok {
				key := u + "::" + strings.Join(segs[1:], "::")
				if d, ok := decls[key]; ok {
					return d, true
				}
			}
		}
		return r3TypeDecl{}, false
	}

	// Compute minimum visibility of all local nominal types/traits appearing in a type (resolving aliases).
	var typeMinVis func(t syntax.Type, curMod string, depth int) r3VisScope
	typeMinVis = func(t syntax.Type, curMod string, depth int) r3VisScope {
		res := r3VisScope{global: true}
		if t == nil || depth > 8 {
			return res
		}
		switch x := t.(type) {
		case *syntax.PathType:
			if x.Path == nil {
				return res
			}
			if x.Path.QSelf != nil {
				res = r3MinVis(res, typeMinVis(x.Path.QSelf, curMod, depth+1))
				if x.Path.QTrait != nil {
					if d, ok := resolvePath(x.Path.QTrait, curMod); ok {
						res = r3MinVis(res, d.vis)
					}
					for _, seg := range x.Path.QTrait.Segments {
						if seg.Args != nil {
							for _, a := range seg.Args.Args {
								if a.Type != nil {
									res = r3MinVis(res, typeMinVis(a.Type, curMod, depth+1))
								}
							}
						}
					}
				}
			}
			if d, ok := resolvePath(x.Path, curMod); ok {
				if d.alias != nil {
					res = r3MinVis(res, typeMinVis(d.alias, d.mod, depth+1))
				} else {
					res = r3MinVis(res, d.vis)
				}
			}
			for _, seg := range x.Path.Segments {
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil {
							res = r3MinVis(res, typeMinVis(a.Type, curMod, depth+1))
						}
					}
					for _, in := range seg.Args.Inputs {
						res = r3MinVis(res, typeMinVis(in, curMod, depth+1))
					}
					if seg.Args.Output != nil {
						res = r3MinVis(res, typeMinVis(seg.Args.Output, curMod, depth+1))
					}
				}
			}
		case *syntax.RefType:
			return typeMinVis(x.Elem, curMod, depth+1)
		case *syntax.PtrType:
			return typeMinVis(x.Elem, curMod, depth+1)
		case *syntax.SliceType:
			return typeMinVis(x.Elem, curMod, depth+1)
		case *syntax.ArrayType:
			return typeMinVis(x.Elem, curMod, depth+1)
		case *syntax.ParenType:
			return typeMinVis(x.Elem, curMod, depth+1)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				res = r3MinVis(res, typeMinVis(el, curMod, depth+1))
			}
		case *syntax.FnPtrType:
			for _, p := range x.Params {
				res = r3MinVis(res, typeMinVis(p, curMod, depth+1))
			}
			if x.Ret != nil {
				res = r3MinVis(res, typeMinVis(x.Ret, curMod, depth+1))
			}
		case *syntax.DynTraitType:
			for _, b := range x.Bounds {
				if b.Trait != nil {
					if d, ok := resolvePath(b.Trait, curMod); ok {
						res = r3MinVis(res, d.vis)
					}
					for _, seg := range b.Trait.Segments {
						if seg.Args != nil {
							for _, a := range seg.Args.Args {
								if a.Type != nil {
									res = r3MinVis(res, typeMinVis(a.Type, curMod, depth+1))
								}
							}
						}
					}
				}
			}
		case *syntax.ImplTraitType:
			for _, b := range x.Bounds {
				if b.Trait != nil {
					if d, ok := resolvePath(b.Trait, curMod); ok {
						res = r3MinVis(res, d.vis)
					}
				}
			}
		}
		return res
	}

	var walk func(items []syntax.Item, curMod string)
	walk = func(items []syntax.Item, curMod string) {
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					next := x.Name
					if curMod != "" {
						next = curMod + "::" + x.Name
					}
					walk(x.Items, next)
				}
			case *syntax.ImplItem:
				if x.Trait == nil {
					continue
				}
				hdrVis := r3VisScope{global: true}
				if d, ok := resolvePath(x.Trait, curMod); ok {
					hdrVis = r3MinVis(hdrVis, d.vis)
				}
				for _, seg := range x.Trait.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								hdrVis = r3MinVis(hdrVis, typeMinVis(a.Type, curMod, 0))
							}
						}
					}
				}
				hdrVis = r3MinVis(hdrVis, typeMinVis(x.SelfTy, curMod, 0))

				for _, sub := range ck.r3ExpandedItems(x.Items) {
					ta, ok := sub.(*syntax.TypeAliasItem)
					if !ok || ta.Type == nil {
						continue
					}
					rhsVis := typeMinVis(ta.Type, curMod, 0)
					if r3VisStrictlyWider(hdrVis, rhsVis) {
						ck.errorf(ta.Pos, "E0446", "private type in public interface")
					}
				}
			}
		}
	}
	walk(f.Items, "")
}

// ---------------------------------------------------------------------------
// 4. E0496: lifetime name shadows a lifetime name already in scope

func (ck *checker) r3CheckLifetimeShadowing(f *syntax.File) {
	cloneScope := func(s map[string]bool) map[string]bool {
		out := make(map[string]bool, len(s))
		for k, v := range s {
			out[k] = v
		}
		return out
	}

	isRealLt := func(lt string) bool {
		return lt != "" && lt != "'_" && lt != "'static"
	}

	var checkType func(t syntax.Type, scope map[string]bool)
	var checkBounds func(bs []syntax.Bound, scope map[string]bool)
	var checkGenerics func(g *syntax.Generics, outer map[string]bool) map[string]bool
	var checkExpr func(e syntax.Expr, scope map[string]bool)
	var walkItems func(items []syntax.Item)

	checkBounds = func(bs []syntax.Bound, scope map[string]bool) {
		for _, b := range bs {
			cur := scope
			if len(b.ForLifetimes) > 0 {
				cur = cloneScope(scope)
				for _, lt := range b.ForLifetimes {
					if !isRealLt(lt) {
						continue
					}
					if scope[lt] {
						ck.errorf(b.LtPos, "E0496", "lifetime name `%s` shadows a lifetime name that is already in scope", lt)
					}
					cur[lt] = true
				}
			}
			if b.Trait != nil {
				for _, seg := range b.Trait.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								checkType(a.Type, cur)
							}
							checkBounds(a.AssocBound, cur)
						}
						for _, in := range seg.Args.Inputs {
							checkType(in, cur)
						}
						if seg.Args.Output != nil {
							checkType(seg.Args.Output, cur)
						}
					}
				}
			}
		}
	}

	checkType = func(t syntax.Type, scope map[string]bool) {
		if t == nil {
			return
		}
		switch x := t.(type) {
		case *syntax.FnPtrType:
			cur := scope
			if len(x.ForLifetimes) > 0 {
				cur = cloneScope(scope)
				for _, lt := range x.ForLifetimes {
					if !isRealLt(lt) {
						continue
					}
					if scope[lt] {
						ck.errorf(x.Pos, "E0496", "lifetime name `%s` shadows a lifetime name that is already in scope", lt)
					}
					cur[lt] = true
				}
			}
			for _, p := range x.Params {
				checkType(p, cur)
			}
			checkType(x.Ret, cur)
		case *syntax.DynTraitType:
			checkBounds(x.Bounds, scope)
		case *syntax.ImplTraitType:
			checkBounds(x.Bounds, scope)
		case *syntax.RefType:
			checkType(x.Elem, scope)
		case *syntax.PtrType:
			checkType(x.Elem, scope)
		case *syntax.SliceType:
			checkType(x.Elem, scope)
		case *syntax.ArrayType:
			checkType(x.Elem, scope)
		case *syntax.ParenType:
			checkType(x.Elem, scope)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				checkType(el, scope)
			}
		case *syntax.PathType:
			if x.Path != nil {
				if x.Path.QSelf != nil {
					checkType(x.Path.QSelf, scope)
				}
				for _, seg := range x.Path.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								checkType(a.Type, scope)
							}
							checkBounds(a.AssocBound, scope)
						}
						for _, in := range seg.Args.Inputs {
							checkType(in, scope)
						}
						if seg.Args.Output != nil {
							checkType(seg.Args.Output, scope)
						}
					}
				}
			}
		}
	}

	checkGenerics = func(g *syntax.Generics, outer map[string]bool) map[string]bool {
		cur := cloneScope(outer)
		if g == nil {
			return cur
		}
		for _, gp := range g.Params {
			if gp.Kind == syntax.LifetimeParam && isRealLt(gp.Name) {
				if outer[gp.Name] {
					ck.errorf(gp.Pos, "E0496", "lifetime name `%s` shadows a lifetime name that is already in scope", gp.Name)
				}
				cur[gp.Name] = true
			}
		}
		for _, gp := range g.Params {
			checkBounds(gp.Bounds, cur)
			if gp.Default != nil {
				checkType(gp.Default, cur)
			}
		}
		for _, wp := range g.Where {
			wcur := cur
			if len(wp.ForLifetimes) > 0 {
				wcur = cloneScope(cur)
				for _, lt := range wp.ForLifetimes {
					if !isRealLt(lt) {
						continue
					}
					if cur[lt] {
						ck.errorf(wp.LtPos, "E0496", "lifetime name `%s` shadows a lifetime name that is already in scope", lt)
					}
					wcur[lt] = true
				}
			}
			checkType(wp.Type, wcur)
			checkBounds(wp.Bounds, wcur)
		}
		return cur
	}

	checkBlock := func(b *syntax.BlockExpr, scope map[string]bool) {
		if b == nil {
			return
		}
		for _, st := range b.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				checkType(s.Type, scope)
				checkExpr(s.Init, scope)
				if s.Else != nil {
					checkExpr(s.Else, scope)
				}
			case *syntax.ExprStmt:
				checkExpr(s.Expr, scope)
			case *syntax.ItemStmt:
				// Nested items start a FRESH lifetime scope!
				walkItems([]syntax.Item{s.Item})
			}
		}
	}

	checkExpr = func(e syntax.Expr, scope map[string]bool) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *syntax.BlockExpr:
			checkBlock(x, scope)
		case *syntax.ClosureExpr:
			cur := scope
			if x.Binder && len(x.BinderNames) > 0 {
				cur = cloneScope(scope)
				for _, lt := range x.BinderNames {
					if strings.HasPrefix(lt, "'") && isRealLt(lt) {
						if scope[lt] {
							ck.errorf(x.BinderPos, "E0496", "lifetime name `%s` shadows a lifetime name that is already in scope", lt)
						}
						cur[lt] = true
					}
				}
			}
			for _, p := range x.Params {
				checkType(p.Type, cur)
			}
			checkType(x.Ret, cur)
			checkExpr(x.Body, cur)
		case *syntax.CastExpr:
			checkExpr(x.X, scope)
			checkType(x.Type, scope)
		case *syntax.IfExpr:
			checkExpr(x.Cond, scope)
			checkBlock(x.Then, scope)
			checkExpr(x.Else, scope)
		case *syntax.WhileExpr:
			checkExpr(x.Cond, scope)
			checkBlock(x.Body, scope)
		case *syntax.LoopExpr:
			checkBlock(x.Body, scope)
		case *syntax.ForExpr:
			checkExpr(x.Iter, scope)
			checkBlock(x.Body, scope)
		case *syntax.MatchExpr:
			checkExpr(x.X, scope)
			for _, a := range x.Arms {
				checkExpr(a.Guard, scope)
				checkExpr(a.Body, scope)
			}
		case *syntax.CallExpr:
			checkExpr(x.Fn, scope)
			for _, a := range x.Args {
				checkExpr(a, scope)
			}
		case *syntax.MethodCallExpr:
			checkExpr(x.Recv, scope)
			if x.Turbo != nil {
				for _, a := range x.Turbo.Args {
					if a.Type != nil {
						checkType(a.Type, scope)
					}
				}
			}
			for _, a := range x.Args {
				checkExpr(a, scope)
			}
		case *syntax.PathExpr:
			if x.Path != nil {
				if x.Path.QSelf != nil {
					checkType(x.Path.QSelf, scope)
				}
				for _, seg := range x.Path.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								checkType(a.Type, scope)
							}
						}
					}
				}
			}
		case *syntax.UnaryExpr:
			checkExpr(x.X, scope)
		case *syntax.RefExpr:
			checkExpr(x.X, scope)
		case *syntax.BinaryExpr:
			checkExpr(x.L, scope)
			checkExpr(x.R, scope)
		case *syntax.AssignExpr:
			checkExpr(x.L, scope)
			checkExpr(x.R, scope)
		case *syntax.ReturnExpr:
			checkExpr(x.X, scope)
		case *syntax.BreakExpr:
			checkExpr(x.X, scope)
		case *syntax.ParenExpr:
			checkExpr(x.X, scope)
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				checkExpr(el, scope)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				checkExpr(el, scope)
			}
		case *syntax.StructExpr:
			for _, fi := range x.Fields {
				checkExpr(fi.Value, scope)
			}
			checkExpr(x.Base, scope)
		}
	}

	checkFn := func(fn *syntax.FnItem, outer map[string]bool) {
		cur := checkGenerics(&fn.Sig.Generics, outer)
		if fn.Sig.SelfParam != nil && fn.Sig.SelfParam.Type != nil {
			checkType(fn.Sig.SelfParam.Type, cur)
		}
		for _, p := range fn.Sig.Params {
			checkType(p.Type, cur)
		}
		checkType(fn.Sig.Ret, cur)
		checkBlock(fn.Body, cur)
	}

	walkItems = func(items []syntax.Item) {
		empty := map[string]bool{}
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					walkItems(x.Items)
				}
			case *syntax.FnItem:
				checkFn(x, empty)
			case *syntax.StructItem:
				cur := checkGenerics(&x.Generics, empty)
				for _, fld := range x.Fields {
					checkType(fld.Type, cur)
				}
			case *syntax.EnumItem:
				cur := checkGenerics(&x.Generics, empty)
				for _, v := range x.Variants {
					for _, fld := range v.Fields {
						checkType(fld.Type, cur)
					}
				}
			case *syntax.TypeAliasItem:
				cur := checkGenerics(&x.Generics, empty)
				checkBounds(x.Bounds, cur)
				checkType(x.Type, cur)
			case *syntax.TraitItem:
				cur := checkGenerics(&x.Generics, empty)
				checkBounds(x.Supertraits, cur)
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					switch s := sub.(type) {
					case *syntax.FnItem:
						checkFn(s, cur)
					case *syntax.TypeAliasItem:
						tcur := checkGenerics(&s.Generics, cur)
						checkBounds(s.Bounds, tcur)
						checkType(s.Type, tcur)
					case *syntax.ConstItem:
						ccur := checkGenerics(&s.Generics, cur)
						checkType(s.Type, ccur)
					}
				}
			case *syntax.ImplItem:
				cur := checkGenerics(&x.Generics, empty)
				checkType(x.SelfTy, cur)
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					switch s := sub.(type) {
					case *syntax.FnItem:
						checkFn(s, cur)
					case *syntax.TypeAliasItem:
						tcur := checkGenerics(&s.Generics, cur)
						checkBounds(s.Bounds, tcur)
						checkType(s.Type, tcur)
					case *syntax.ConstItem:
						ccur := checkGenerics(&s.Generics, cur)
						checkType(s.Type, ccur)
					}
				}
			}
		}
	}
	walkItems(f.Items)
}

// ---------------------------------------------------------------------------
// 5. E0572: return statement outside of function body

func (ck *checker) r3CheckReturnOutsideFn(f *syntax.File) {
	var walkExpr func(e syntax.Expr, inFn bool)
	var walkType func(t syntax.Type)
	var walkItems func(items []syntax.Item)

	walkType = func(t syntax.Type) {
		if t == nil {
			return
		}
		switch x := t.(type) {
		case *syntax.ArrayType:
			walkType(x.Elem)
			walkExpr(x.Len, false)
		case *syntax.PathType:
			if x.Path != nil {
				for _, seg := range x.Path.Segments {
					if seg.Args != nil {
						for _, a := range seg.Args.Args {
							if a.Type != nil {
								walkType(a.Type)
							}
							if a.Const != nil {
								walkExpr(a.Const, false)
							}
						}
					}
				}
			}
		case *syntax.RefType:
			walkType(x.Elem)
		case *syntax.PtrType:
			walkType(x.Elem)
		case *syntax.SliceType:
			walkType(x.Elem)
		case *syntax.ParenType:
			walkType(x.Elem)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				walkType(el)
			}
		}
	}

	walkBlock := func(b *syntax.BlockExpr, inFn bool) {
		if b == nil {
			return
		}
		curFn := inFn
		if b.Const {
			curFn = false
		} else if b.Async {
			curFn = true
		}
		for _, st := range b.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				walkType(s.Type)
				walkExpr(s.Init, curFn)
				if s.Else != nil {
					walkExpr(s.Else, curFn)
				}
			case *syntax.ExprStmt:
				walkExpr(s.Expr, curFn)
			case *syntax.ItemStmt:
				walkItems([]syntax.Item{s.Item})
			case *syntax.MacroStmt:
				if s.Mac != nil {
					if ex, ok := ck.in.g.macroCache[s.Mac].(stmtExpansion); ok {
						if ex.expr != nil {
							walkExpr(ex.expr, curFn)
						}
						for _, es := range ex.stmts {
							if sub, ok := es.(*syntax.ExprStmt); ok {
								walkExpr(sub.Expr, curFn)
							} else if sub, ok := es.(*syntax.LetStmt); ok {
								walkExpr(sub.Init, curFn)
							} else if sub, ok := es.(*syntax.ItemStmt); ok {
								walkItems([]syntax.Item{sub.Item})
							}
						}
					}
				}
			}
		}
	}

	walkExpr = func(e syntax.Expr, inFn bool) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *syntax.ReturnExpr:
			if !inFn {
				ck.errorf(x.Pos, "E0572", "return statement outside of function body")
			}
			walkExpr(x.X, inFn)
		case *syntax.ClosureExpr:
			walkExpr(x.Body, true)
		case *syntax.BlockExpr:
			walkBlock(x, inFn)
		case *syntax.MacroExpr:
			if x.Mac != nil {
				if ex, ok := ck.in.g.macroCache[x.Mac].(syntax.Expr); ok && ex != nil {
					walkExpr(ex, inFn)
				}
			}
		case *syntax.IfExpr:
			walkExpr(x.Cond, inFn)
			walkBlock(x.Then, inFn)
			walkExpr(x.Else, inFn)
		case *syntax.LetExpr:
			walkExpr(x.X, inFn)
		case *syntax.WhileExpr:
			walkExpr(x.Cond, inFn)
			walkBlock(x.Body, inFn)
		case *syntax.LoopExpr:
			walkBlock(x.Body, inFn)
		case *syntax.ForExpr:
			walkExpr(x.Iter, inFn)
			walkBlock(x.Body, inFn)
		case *syntax.MatchExpr:
			walkExpr(x.X, inFn)
			for _, a := range x.Arms {
				walkExpr(a.Guard, inFn)
				walkExpr(a.Body, inFn)
			}
		case *syntax.CallExpr:
			walkExpr(x.Fn, inFn)
			for _, a := range x.Args {
				walkExpr(a, inFn)
			}
		case *syntax.MethodCallExpr:
			walkExpr(x.Recv, inFn)
			for _, a := range x.Args {
				walkExpr(a, inFn)
			}
		case *syntax.UnaryExpr:
			walkExpr(x.X, inFn)
		case *syntax.RefExpr:
			walkExpr(x.X, inFn)
		case *syntax.BinaryExpr:
			walkExpr(x.L, inFn)
			walkExpr(x.R, inFn)
		case *syntax.AssignExpr:
			walkExpr(x.L, inFn)
			walkExpr(x.R, inFn)
		case *syntax.CastExpr:
			walkExpr(x.X, inFn)
			walkType(x.Type)
		case *syntax.TryExpr:
			walkExpr(x.X, inFn)
		case *syntax.AwaitExpr:
			walkExpr(x.X, inFn)
		case *syntax.BreakExpr:
			walkExpr(x.X, inFn)
		case *syntax.ParenExpr:
			walkExpr(x.X, inFn)
		case *syntax.FieldExpr:
			walkExpr(x.X, inFn)
		case *syntax.IndexExpr:
			walkExpr(x.X, inFn)
			walkExpr(x.Index, inFn)
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				walkExpr(el, inFn)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				walkExpr(el, inFn)
			}
		case *syntax.ArrayRepeatExpr:
			walkExpr(x.Elem, inFn)
			walkExpr(x.Len, false)
		case *syntax.StructExpr:
			for _, fi := range x.Fields {
				walkExpr(fi.Value, inFn)
			}
			walkExpr(x.Base, inFn)
		case *syntax.RangeExpr:
			walkExpr(x.Lo, inFn)
			walkExpr(x.Hi, inFn)
		}
	}

	walkItems = func(items []syntax.Item) {
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.FnItem:
				for _, p := range x.Sig.Params {
					walkType(p.Type)
				}
				walkType(x.Sig.Ret)
				walkBlock(x.Body, true)
			case *syntax.ConstItem:
				walkType(x.Type)
				walkExpr(x.Value, false)
			case *syntax.StaticItem:
				walkType(x.Type)
				walkExpr(x.Value, false)
			case *syntax.EnumItem:
				for _, v := range x.Variants {
					walkExpr(v.Discriminant, false)
				}
			case *syntax.StructItem:
				for _, fld := range x.Fields {
					walkType(fld.Type)
					walkExpr(fld.Default, false)
				}
			case *syntax.ModItem:
				if x.Inline {
					walkItems(x.Items)
				}
			case *syntax.TraitItem:
				walkItems(x.Items)
			case *syntax.ImplItem:
				walkItems(x.Items)
			}
		}
	}
	walkItems(f.Items)
}

// ---------------------------------------------------------------------------
// 6. E0601: strictly crates.io-safe missing `main` cases
//    (a) `#![cfg(false)]` on a file with 0 items
//    (b) `#[test] fn main() {}` at crate root with no non-lib crate_type and no other main

func (ck *checker) r3CheckElidedMainE0601(f *syntax.File) {
	if !ck.isBinCrate(f) {
		return
	}
	isNonBin := false
	hasCfgFalse := false
	for _, a := range f.Attrs {
		if a.Path == "no_main" || a.Path == "rustc_main" {
			return
		}
		if a.Inner && a.Path == "cfg" {
			// Match `#![cfg(false)]` regardless of whether parens are included in Tokens.
			var idents []string
			for _, tok := range a.Tokens {
				if tok.Text == "(" || tok.Text == ")" {
					continue
				}
				idents = append(idents, tok.Text)
			}
			if len(idents) == 1 && idents[0] == "false" {
				hasCfgFalse = true
			}
		}
		if a.Inner && a.Path == "crate_type" {
			for _, tok := range a.Tokens {
				if tok.Kind == syntax.Str && tok.Val != "bin" {
					isNonBin = true
				}
			}
		}
	}
	if isNonBin {
		return
	}
	eofPos := eofPosOf(ck.in.g.src)
	if hasCfgFalse && len(f.Items) == 0 {
		ck.errorf(eofPos, "E0601", "`main` function not found in crate")
		return
	}
	// Check for top-level `#[test] fn main()` (elided when not compiling tests) with no other non-test `fn main()`.
	hasTestMain := false
	hasRealMain := false
	hasPub := false
	for _, it := range f.Items {
		if itemVis(it).Pub {
			hasPub = true
		}
		if fn, ok := it.(*syntax.FnItem); ok && fn.Name == "main" {
			if hasAttr(fn.Attrs, "test") {
				hasTestMain = true
			} else if ck.in.cfgAttrs(fn.Attrs) {
				hasRealMain = true
			}
		}
	}
	if hasTestMain && !hasRealMain && !hasPub && ck.selfContainedFile() {
		ck.errorf(eofPos, "E0601", "`main` function not found in crate")
	}
}

// ---------------------------------------------------------------------------
// 7. E0728: `await` is only allowed inside `async` functions and blocks

func (ck *checker) r3CheckAwaitOutsideAsync(f *syntax.File) {
	var walkExpr func(e syntax.Expr, inAsync bool)
	var walkBlock func(b *syntax.BlockExpr, inAsync bool)
	var walkItems func(items []syntax.Item)

	walkBlock = func(b *syntax.BlockExpr, inAsync bool) {
		if b == nil {
			return
		}
		cur := inAsync
		if b.Async {
			cur = true
		} else if b.Const {
			cur = false
		}
		for _, st := range b.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				walkExpr(s.Init, cur)
				if s.Else != nil {
					walkBlock(s.Else, cur)
				}
			case *syntax.ExprStmt:
				walkExpr(s.Expr, cur)
			case *syntax.ItemStmt:
				walkItems([]syntax.Item{s.Item})
			case *syntax.MacroStmt:
				if s.Mac != nil {
					if ex, ok := ck.in.g.macroCache[s.Mac].(stmtExpansion); ok {
						if ex.expr != nil {
							walkExpr(ex.expr, cur)
						}
						for _, es := range ex.stmts {
							if sub, ok := es.(*syntax.ExprStmt); ok {
								walkExpr(sub.Expr, cur)
							} else if sub, ok := es.(*syntax.LetStmt); ok {
								walkExpr(sub.Init, cur)
							} else if sub, ok := es.(*syntax.ItemStmt); ok {
								walkItems([]syntax.Item{sub.Item})
							}
						}
					}
				}
			}
		}
	}

	walkExpr = func(e syntax.Expr, inAsync bool) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *syntax.AwaitExpr:
			if !inAsync {
				pos := x.Pos
				if pos.Col > 0 {
					pos.Col++
				}
				ck.errorf(pos, "E0728", "`await` is only allowed inside `async` functions and blocks")
			}
			walkExpr(x.X, inAsync)
		case *syntax.BlockExpr:
			walkBlock(x, inAsync)
		case *syntax.ClosureExpr:
			walkExpr(x.Body, x.Async)
		case *syntax.MacroExpr:
			if x.Mac != nil {
				if ex, ok := ck.in.g.macroCache[x.Mac].(syntax.Expr); ok && ex != nil {
					walkExpr(ex, inAsync)
				}
			}
		case *syntax.IfExpr:
			walkExpr(x.Cond, inAsync)
			walkBlock(x.Then, inAsync)
			walkExpr(x.Else, inAsync)
		case *syntax.LetExpr:
			walkExpr(x.X, inAsync)
		case *syntax.WhileExpr:
			walkExpr(x.Cond, inAsync)
			walkBlock(x.Body, inAsync)
		case *syntax.LoopExpr:
			walkBlock(x.Body, inAsync)
		case *syntax.ForExpr:
			walkExpr(x.Iter, inAsync)
			walkBlock(x.Body, inAsync)
		case *syntax.MatchExpr:
			walkExpr(x.X, inAsync)
			for _, a := range x.Arms {
				walkExpr(a.Guard, inAsync)
				walkExpr(a.Body, inAsync)
			}
		case *syntax.CallExpr:
			walkExpr(x.Fn, inAsync)
			for _, a := range x.Args {
				walkExpr(a, inAsync)
			}
		case *syntax.MethodCallExpr:
			walkExpr(x.Recv, inAsync)
			for _, a := range x.Args {
				walkExpr(a, inAsync)
			}
		case *syntax.UnaryExpr:
			walkExpr(x.X, inAsync)
		case *syntax.RefExpr:
			walkExpr(x.X, inAsync)
		case *syntax.BinaryExpr:
			walkExpr(x.L, inAsync)
			walkExpr(x.R, inAsync)
		case *syntax.AssignExpr:
			walkExpr(x.L, inAsync)
			walkExpr(x.R, inAsync)
		case *syntax.CastExpr:
			walkExpr(x.X, inAsync)
		case *syntax.TryExpr:
			walkExpr(x.X, inAsync)
		case *syntax.ReturnExpr:
			walkExpr(x.X, inAsync)
		case *syntax.BreakExpr:
			walkExpr(x.X, inAsync)
		case *syntax.ParenExpr:
			walkExpr(x.X, inAsync)
		case *syntax.FieldExpr:
			walkExpr(x.X, inAsync)
		case *syntax.IndexExpr:
			walkExpr(x.X, inAsync)
			walkExpr(x.Index, inAsync)
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				walkExpr(el, inAsync)
			}
		case *syntax.ArrayExpr:
			for _, el := range x.Elems {
				walkExpr(el, inAsync)
			}
		case *syntax.ArrayRepeatExpr:
			walkExpr(x.Elem, inAsync)
			walkExpr(x.Len, false)
		case *syntax.StructExpr:
			for _, fi := range x.Fields {
				walkExpr(fi.Value, inAsync)
			}
			walkExpr(x.Base, inAsync)
		case *syntax.RangeExpr:
			walkExpr(x.Lo, inAsync)
			walkExpr(x.Hi, inAsync)
		case *syntax.FormatArgsExpr:
			for _, a := range x.Args {
				walkExpr(a, inAsync)
			}
		}
	}

	walkItems = func(items []syntax.Item) {
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.FnItem:
				walkBlock(x.Body, x.Sig.Async)
			case *syntax.ConstItem:
				walkExpr(x.Value, false)
			case *syntax.StaticItem:
				walkExpr(x.Value, false)
			case *syntax.ModItem:
				if x.Inline {
					walkItems(x.Items)
				}
			case *syntax.TraitItem:
				walkItems(x.Items)
			case *syntax.ImplItem:
				walkItems(x.Items)
			}
		}
	}
	walkItems(f.Items)
}

// ---------------------------------------------------------------------------
// 8. E0733: recursion in an async fn requires boxing

func (ck *checker) r3CheckAsyncRecursion(f *syntax.File, idx *ncCrateIndex) {
	// Collect direct awaited calls inside an async fn body (skipping Box::pin / Box::new / closures / nested fns).
	isBoxedCall := func(e syntax.Expr) bool {
		ce, ok := r3UnparenExpr(e).(*syntax.CallExpr)
		if !ok {
			return false
		}
		pe, ok := ce.Fn.(*syntax.PathExpr)
		if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
			return false
		}
		tyName := pe.Path.Segments[len(pe.Path.Segments)-2].Name
		fnName := pe.Path.Segments[len(pe.Path.Segments)-1].Name
		return (tyName == "Box" && (fnName == "pin" || fnName == "new")) || (tyName == "Pin" && fnName == "from")
	}

	isSelfExpr := func(e syntax.Expr) bool {
		e = r3UnparenExpr(e)
		if ue, ok := e.(*syntax.UnaryExpr); ok && ue.Op == "*" {
			e = r3UnparenExpr(ue.X)
		}
		if re, ok := e.(*syntax.RefExpr); ok {
			e = r3UnparenExpr(re.X)
		}
		pe, ok := e.(*syntax.PathExpr)
		return ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self"
	}

	// Collect awaited expressions inside a block (without entering nested fns/closures or boxed wrappers).
	collectAwaits := func(body *syntax.BlockExpr) []*syntax.AwaitExpr {
		var out []*syntax.AwaitExpr
		var walk func(n any)
		walk = func(n any) {
			if n == nil {
				return
			}
			switch x := n.(type) {
			case *syntax.FnItem, *syntax.ClosureExpr:
				return
			case *syntax.CallExpr:
				if isBoxedCall(x) {
					return
				}
				walk(x.Fn)
				for _, a := range x.Args {
					walk(a)
				}
			case *syntax.AwaitExpr:
				out = append(out, x)
				walk(x.X)
			case *syntax.BlockExpr:
				if x == nil {
					return
				}
				for _, st := range x.Stmts {
					walk(st)
				}
			case *syntax.LetStmt:
				walk(x.Init)
				walk(x.Else)
			case *syntax.ExprStmt:
				walk(x.Expr)
			case *syntax.IfExpr:
				walk(x.Cond)
				walk(x.Then)
				walk(x.Else)
			case *syntax.WhileExpr:
				walk(x.Cond)
				walk(x.Body)
			case *syntax.LoopExpr:
				walk(x.Body)
			case *syntax.ForExpr:
				walk(x.Iter)
				walk(x.Body)
			case *syntax.MatchExpr:
				walk(x.X)
				for _, a := range x.Arms {
					walk(a.Guard)
					walk(a.Body)
				}
			case *syntax.MethodCallExpr:
				walk(x.Recv)
				for _, a := range x.Args {
					walk(a)
				}
			case *syntax.BinaryExpr:
				walk(x.L)
				walk(x.R)
			case *syntax.AssignExpr:
				walk(x.L)
				walk(x.R)
			case *syntax.UnaryExpr:
				walk(x.X)
			case *syntax.RefExpr:
				walk(x.X)
			case *syntax.TryExpr:
				walk(x.X)
			case *syntax.ReturnExpr:
				walk(x.X)
			case *syntax.BreakExpr:
				walk(x.X)
			case *syntax.ParenExpr:
				walk(x.X)
			case *syntax.TupleExpr:
				for _, el := range x.Elems {
					walk(el)
				}
			}
		}
		walk(body)
		return out
	}

	// Track cyclic trait associated types: traitName -> true if some impl has `type Assoc = SelfTy` (same type).
	cyclicAssocTrait := map[string]bool{}
	ck.r3WalkExpanded(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || im.Trait == nil || !ck.in.cfgAttrs(im.Attrs) {
			return true
		}
		selfName := ""
		if pt, ok := r3StripParensType(im.SelfTy).(*syntax.PathType); ok {
			selfName = r3LastSegName(pt.Path)
		}
		if selfName == "" {
			return true
		}
		trName := r3LastSegName(im.Trait)
		for _, sub := range ck.r3ExpandedItems(im.Items) {
			if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Type != nil {
				if pt, ok := r3StripParensType(ta.Type).(*syntax.PathType); ok && r3LastSegName(pt.Path) == selfName {
					cyclicAssocTrait[trName] = true
				}
			}
		}
		return true
	})

	// Check each module scope for free async fn cycles and impl async method recursion.
	var checkScope func(items []syntax.Item)
	checkScope = func(items []syntax.Item) {
		expanded := ck.r3ExpandedItems(items)
		freeAsync := map[string]*syntax.FnItem{}
		for _, it := range expanded {
			if fn, ok := it.(*syntax.FnItem); ok && fn.Sig.Async && fn.Body != nil {
				freeAsync[fn.Name] = fn
			}
		}
		// Build free async call graph via direct `.await` calls.
		edges := map[string]map[string]bool{}
		for name, fn := range freeAsync {
			for _, aw := range collectAwaits(fn.Body) {
				if ce, ok := r3UnparenExpr(aw.X).(*syntax.CallExpr); ok {
					if pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
						callee := pe.Path.Segments[0].Name
						if freeAsync[callee] != nil {
							if edges[name] == nil {
								edges[name] = map[string]bool{}
							}
							edges[name][callee] = true
						}
					}
				}
			}
		}
		// Reachability check for cycles among free async fns.
		for name, fn := range freeAsync {
			vis := map[string]bool{}
			var reaches func(cur string) bool
			reaches = func(cur string) bool {
				for nxt := range edges[cur] {
					if nxt == name {
						return true
					}
					if !vis[nxt] {
						vis[nxt] = true
						if reaches(nxt) {
							return true
						}
					}
				}
				return false
			}
			if reaches(name) {
				ck.errorf(fn.Pos, "E0733", "recursion in an async fn requires boxing")
			}
		}

		for _, it := range expanded {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					checkScope(x.Items)
				}
			case *syntax.ImplItem:
				trName := r3LastSegName(x.Trait)
				selfIsTyParam := false
				selfTyParamName := ""
				if pt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
					cand := pt.Path.Segments[0].Name
					for _, gp := range x.Generics.Params {
						if gp.Kind == syntax.TypeParam && gp.Name == cand {
							selfIsTyParam = true
							selfTyParamName = cand
							break
						}
					}
				}
				// Check if impl's blanket Self type parameter is bounded by a trait with cyclic associated type.
				hasCyclicBound := false
				if selfIsTyParam {
					for _, gp := range x.Generics.Params {
						if gp.Name == selfTyParamName {
							for _, b := range gp.Bounds {
								if cyclicAssocTrait[r3LastSegName(b.Trait)] {
									hasCyclicBound = true
								}
							}
						}
					}
					for _, wp := range x.Generics.Where {
						if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && r3LastSegName(pt.Path) == selfTyParamName {
							for _, b := range wp.Bounds {
								if cyclicAssocTrait[r3LastSegName(b.Trait)] {
									hasCyclicBound = true
								}
							}
						}
					}
				}

				for _, sub := range ck.r3ExpandedItems(x.Items) {
					fn, ok := sub.(*syntax.FnItem)
					if !ok || !fn.Sig.Async || fn.Body == nil {
						continue
					}
					reported := false
					for _, aw := range collectAwaits(fn.Body) {
						if reported {
							break
						}
						inner := r3UnparenExpr(aw.X)
						switch call := inner.(type) {
						case *syntax.MethodCallExpr:
							if call.Method != fn.Name {
								continue
							}
							if isSelfExpr(call.Recv) {
								ck.errorf(fn.Pos, "E0733", "recursion in an async fn requires boxing")
								reported = true
							} else if selfIsTyParam && hasCyclicBound {
								// Indirect blanket recursion: `self.first().await.second().await`
								if innerAw, ok := r3UnparenExpr(call.Recv).(*syntax.AwaitExpr); ok {
									if mc2, ok := r3UnparenExpr(innerAw.X).(*syntax.MethodCallExpr); ok && isSelfExpr(mc2.Recv) {
										ck.errorf(fn.Pos, "E0733", "recursion in an async fn requires boxing")
										reported = true
									}
								}
							}
						case *syntax.CallExpr:
							if pe, ok := r3UnparenExpr(call.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
								mname := pe.Path.Segments[len(pe.Path.Segments)-1].Name
								owner := pe.Path.Segments[len(pe.Path.Segments)-2].Name
								if mname == fn.Name && ((owner == "Self" && trName == "") || (trName != "" && owner == trName)) {
									if len(call.Args) == 0 || isSelfExpr(call.Args[0]) {
										ck.errorf(fn.Pos, "E0733", "recursion in an async fn requires boxing")
										reported = true
									}
								}
							}
						}
					}
				}
			}
		}
	}
	checkScope(f.Items)
}

// ---------------------------------------------------------------------------
// 9. E0381: possibly-uninitialized variable used after `while`/`for` loop

var r3ReadOnlyMacros = map[string]bool{
	"println": true, "print": true, "eprintln": true, "eprint": true,
	"format": true, "format_args": true, "dbg": true,
	"assert": true, "assert_eq": true, "assert_ne": true,
	"debug_assert": true, "debug_assert_eq": true, "debug_assert_ne": true,
	"panic": true, "todo": true, "unimplemented": true, "unreachable": true,
}

func (ck *checker) r3CheckWhileUninitE0381(f *syntax.File) {
	// Check straight-line definite initialization of `let [mut] x [: T];` locals
	// across `while` loops in a block.
	var exprReadsIdent func(e syntax.Expr, name string) (syntax.Pos, bool)
	exprReadsIdent = func(e syntax.Expr, name string) (syntax.Pos, bool) {
		if e == nil {
			return syntax.Pos{}, false
		}
		switch x := e.(type) {
		case *syntax.PathExpr:
			if x.Path != nil && !x.Path.Global && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == name {
				return x.Path.Pos, true
			}
		case *syntax.AssignExpr:
			if x.Op == "=" {
				// Pure LHS `x = rhs`: only check rhs!
				if pe, ok := r3UnparenExpr(x.L).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
					return exprReadsIdent(x.R, name)
				}
			}
			if pos, ok := exprReadsIdent(x.L, name); ok {
				return pos, true
			}
			return exprReadsIdent(x.R, name)
		case *syntax.MacroExpr:
			if x.Mac != nil && r3ReadOnlyMacros[r3LastSegName(x.Mac.Path)] {
				for _, tok := range x.Mac.Tokens {
					if tok.Kind == syntax.Ident && tok.Text == name {
						return tok.Pos, true
					}
				}
			}
			if x.Mac != nil {
				if ex, ok := ck.in.g.macroCache[x.Mac].(syntax.Expr); ok && ex != nil {
					return exprReadsIdent(ex, name)
				}
			}
		case *syntax.FormatArgsExpr:
			for _, a := range x.Args {
				if pos, ok := exprReadsIdent(a, name); ok {
					return pos, true
				}
			}
		case *syntax.ReturnExpr:
			return exprReadsIdent(x.X, name)
		case *syntax.BreakExpr:
			return exprReadsIdent(x.X, name)
		case *syntax.CallExpr:
			if pos, ok := exprReadsIdent(x.Fn, name); ok {
				return pos, true
			}
			for _, a := range x.Args {
				if pos, ok := exprReadsIdent(a, name); ok {
					return pos, true
				}
			}
		case *syntax.MethodCallExpr:
			if pos, ok := exprReadsIdent(x.Recv, name); ok {
				return pos, true
			}
			for _, a := range x.Args {
				if pos, ok := exprReadsIdent(a, name); ok {
					return pos, true
				}
			}
		case *syntax.BinaryExpr:
			if pos, ok := exprReadsIdent(x.L, name); ok {
				return pos, true
			}
			return exprReadsIdent(x.R, name)
		case *syntax.UnaryExpr:
			return exprReadsIdent(x.X, name)
		case *syntax.RefExpr:
			return exprReadsIdent(x.X, name)
		case *syntax.ParenExpr:
			return exprReadsIdent(x.X, name)
		case *syntax.CastExpr:
			return exprReadsIdent(x.X, name)
		case *syntax.FieldExpr:
			return exprReadsIdent(x.X, name)
		case *syntax.IndexExpr:
			if pos, ok := exprReadsIdent(x.X, name); ok {
				return pos, true
			}
			return exprReadsIdent(x.Index, name)
		case *syntax.TupleExpr:
			for _, el := range x.Elems {
				if pos, ok := exprReadsIdent(el, name); ok {
					return pos, true
				}
			}
		}
		return syntax.Pos{}, false
	}

	var stmtAssignsIdent func(st syntax.Stmt, name string) (definite bool, conservative bool)
	stmtAssignsIdent = func(st syntax.Stmt, name string) (bool, bool) {
		switch s := st.(type) {
		case *syntax.LetStmt:
			// Shadowing `let x = ...` stops tracking the outer `x`.
			shadowed := false
			visitSyntax(s.Pat, func(n any) bool {
				if ip, ok := n.(*syntax.IdentPat); ok && ip.Name == name {
					shadowed = true
				}
				return true
			})
			if shadowed {
				return true, true
			}
			return false, false
		case *syntax.ExprStmt:
			switch e := r3UnparenExpr(s.Expr).(type) {
			case *syntax.AssignExpr:
				if e.Op == "=" {
					if pe, ok := r3UnparenExpr(e.L).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
						return true, false
					}
					// Field/tuple assignment: conservative
					hasName := false
					visitSyntax(e.L, func(n any) bool {
						if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
							hasName = true
						}
						return true
					})
					if hasName {
						return false, true
					}
				}
			case *syntax.WhileExpr, *syntax.ForExpr:
				// `while` and `for` NEVER definitely initialize!
				return false, false
			case *syntax.IfExpr, *syntax.MatchExpr, *syntax.LoopExpr, *syntax.BlockExpr:
				// If it mentions `name` in an assignment/init, be conservative so we don't false-positive on valid `if/else`/`loop`/`match` init.
				mentions := false
				visitSyntax(e, func(n any) bool {
					if ae, ok := n.(*syntax.AssignExpr); ok {
						visitSyntax(ae.L, func(ln any) bool {
							if pe, ok := ln.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == name {
								mentions = true
							}
							return true
						})
					}
					return true
				})
				if mentions {
					return false, true
				}
			}
		case *syntax.MacroStmt:
			if s.Mac != nil && !r3ReadOnlyMacros[r3LastSegName(s.Mac.Path)] {
				for _, tok := range s.Mac.Tokens {
					if tok.Kind == syntax.Ident && tok.Text == name {
						return false, true
					}
				}
			}
		}
		return false, false
	}

	ck.r3WalkExpanded(f, func(n any) bool {
		b, ok := n.(*syntax.BlockExpr)
		if !ok {
			return true
		}
		for i, st := range b.Stmts {
			ls, ok := st.(*syntax.LetStmt)
			if !ok || ls.Init != nil {
				continue
			}
			ip, ok := ls.Pat.(*syntax.IdentPat)
			if !ok || ip.Name == "" || ip.Name == "_" {
				continue
			}
			name := ip.Name
			sawWhile := false
			inited := false
			for j := i + 1; j < len(b.Stmts); j++ {
				sj := b.Stmts[j]
				if es, ok := sj.(*syntax.ExprStmt); ok {
					if _, isW := r3UnparenExpr(es.Expr).(*syntax.WhileExpr); isW {
						sawWhile = true
						continue
					}
				}
				if sawWhile && !inited {
					// Check if this statement reads `name`!
					var readPos syntax.Pos
					readFound := false
					switch cur := sj.(type) {
					case *syntax.ExprStmt:
						readPos, readFound = exprReadsIdent(cur.Expr, name)
					case *syntax.LetStmt:
						readPos, readFound = exprReadsIdent(cur.Init, name)
					case *syntax.MacroStmt:
						if cur.Mac != nil && r3ReadOnlyMacros[r3LastSegName(cur.Mac.Path)] {
							for _, tok := range cur.Mac.Tokens {
								if tok.Kind == syntax.Ident && tok.Text == name {
									readPos, readFound = tok.Pos, true
									break
								}
							}
						}
					}
					if readFound {
						ck.errorf(readPos, "E0381", "used binding `%s` is possibly-uninitialized", name)
						break
					}
				}
				def, cons := stmtAssignsIdent(sj, name)
				if def || cons {
					inited = true
					break
				}
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 10. E0509: cannot move out of type implementing `Drop`

func (ck *checker) r3CheckDropMoveE0509(f *syntax.File, idx *ncCrateIndex) {
	// Collect structs that directly implement `Drop`.
	dropStructs := map[string]*syntax.StructItem{}
	ck.r3WalkExpanded(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || im.Trait == nil || !ck.in.cfgAttrs(im.Attrs) {
			return true
		}
		if r3LastSegName(im.Trait) == "Drop" {
			if pt, ok := r3StripParensType(im.SelfTy).(*syntax.PathType); ok {
				name := r3LastSegName(pt.Path)
				if st := idx.structs[name]; st != nil {
					dropStructs[name] = st
				}
			}
		}
		return true
	})
	if len(dropStructs) == 0 {
		return
	}

	isDefinitelyNonCopy := func(t syntax.Type) bool {
		t = ncResolveAlias(r3StripParensType(t), idx, 0)
		switch x := t.(type) {
		case *syntax.RefType:
			return x.Mut // `&mut T` is NOT Copy!
		case *syntax.PathType:
			name := r3LastSegName(x.Path)
			switch name {
			case "String", "Vec", "Box", "HashMap", "BTreeMap", "HashSet", "BTreeSet", "OsString", "PathBuf", "CString", "Mutex", "RwLock", "File":
				return true
			}
			if dropStructs[name] != nil {
				return true
			}
		}
		return false
	}

	fieldIsNonCopy := func(st *syntax.StructItem, fieldName string, tupleIdx int) bool {
		if st == nil {
			return false
		}
		if tupleIdx >= 0 {
			if tupleIdx < len(st.Fields) {
				return isDefinitelyNonCopy(st.Fields[tupleIdx].Type)
			}
			return false
		}
		for _, fld := range st.Fields {
			if fld.Name == fieldName {
				return isDefinitelyNonCopy(fld.Type)
			}
		}
		return false
	}

	// Check each function body.
	ck.r3WalkExpanded(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || fn.Body == nil || !ck.in.cfgAttrs(fn.Attrs) {
			return true
		}
		// Map local variable name -> struct name (when definitively by-value Drop struct).
		varDropStruct := map[string]*syntax.StructItem{}
		for _, p := range fn.Sig.Params {
			if ip, ok := p.Pat.(*syntax.IdentPat); ok && p.Type != nil {
				if pt, ok := r3StripParensType(p.Type).(*syntax.PathType); ok {
					if st := dropStructs[r3LastSegName(pt.Path)]; st != nil {
						varDropStruct[ip.Name] = st
					}
				}
			}
		}

		// Record `let x = S { ... };` / `let x = S(...);` / `let x: S = ...;`.
		visitSyntax(fn.Body, func(node any) bool {
			ls, ok := node.(*syntax.LetStmt)
			if !ok {
				return true
			}
			ip, ok := ls.Pat.(*syntax.IdentPat)
			if !ok || ip.Name == "_" {
				return true
			}
			if ls.Type != nil {
				if pt, ok := r3StripParensType(ls.Type).(*syntax.PathType); ok {
					if st := dropStructs[r3LastSegName(pt.Path)]; st != nil {
						varDropStruct[ip.Name] = st
					}
				}
			}
			if ls.Init != nil {
				switch init := r3UnparenExpr(ls.Init).(type) {
				case *syntax.StructExpr:
					if st := dropStructs[r3LastSegName(init.Path)]; st != nil {
						varDropStruct[ip.Name] = st
					}
				case *syntax.CallExpr:
					if pe, ok := r3UnparenExpr(init.Fn).(*syntax.PathExpr); ok {
						if st := dropStructs[r3LastSegName(pe.Path)]; st != nil {
							varDropStruct[ip.Name] = st
						}
					}
				}
			}
			return true
		})

		// Check destructuring patterns, destructuring assignments, and `let p = s.field;` moves.
		checkPatMovesDrop := func(p syntax.Pat, st *syntax.StructItem, pos syntax.Pos) {
			switch pat := p.(type) {
			case *syntax.StructPat:
				if pat.Path == nil || dropStructs[r3LastSegName(pat.Path)] == nil {
					return
				}
				target := dropStructs[r3LastSegName(pat.Path)]
				for _, fp := range pat.Fields {
					if !fieldIsNonCopy(target, fp.Name, -1) {
						continue
					}
					if fp.Pat == nil {
						// Shorthand `X { x }` moves by value!
						ck.errorf(pos, "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", target.Name)
						return
					}
					if ip, ok := fp.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Name != "_" {
						ck.errorf(pos, "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", target.Name)
						return
					}
				}
			case *syntax.TupleStructPat:
				if pat.Path == nil || dropStructs[r3LastSegName(pat.Path)] == nil {
					return
				}
				target := dropStructs[r3LastSegName(pat.Path)]
				for i, ep := range pat.Elems {
					if !fieldIsNonCopy(target, "", i) {
						continue
					}
					if ip, ok := ep.(*syntax.IdentPat); ok && !ip.ByRef && ip.Name != "_" {
						ck.errorf(pos, "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", target.Name)
						return
					}
				}
			}
		}

		visitSyntax(fn.Body, func(node any) bool {
			switch x := node.(type) {
			case *syntax.MatchExpr:
				// Only if scrutinee is a by-value Drop struct variable or literal.
				var st *syntax.StructItem
				if pe, ok := r3UnparenExpr(x.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					st = varDropStruct[pe.Path.Segments[0].Name]
				} else if se, ok := r3UnparenExpr(x.X).(*syntax.StructExpr); ok {
					st = dropStructs[r3LastSegName(se.Path)]
				}
				if st != nil {
					for _, arm := range x.Arms {
						checkPatMovesDrop(arm.Pat, st, x.X.ExprPos())
					}
				}
			case *syntax.AssignExpr:
				if x.Op == "=" {
					// Destructuring assignment `Thing(lhs) = rhs;` or `Thing { f: lhs } = rhs;`
					switch lhs := r3UnparenExpr(x.L).(type) {
					case *syntax.CallExpr:
						if pe, ok := r3UnparenExpr(lhs.Fn).(*syntax.PathExpr); ok {
							if st := dropStructs[r3LastSegName(pe.Path)]; st != nil {
								for i, arg := range lhs.Args {
									if _, isUnder := arg.(*syntax.UnderscoreExpr); isUnder {
										continue
									}
									if fieldIsNonCopy(st, "", i) {
										ck.errorf(x.R.ExprPos(), "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", st.Name)
										break
									}
								}
							}
						}
					case *syntax.StructExpr:
						if st := dropStructs[r3LastSegName(lhs.Path)]; st != nil {
							for _, fi := range lhs.Fields {
								if _, isUnder := fi.Value.(*syntax.UnderscoreExpr); isUnder {
									continue
								}
								if fieldIsNonCopy(st, fi.Name, -1) {
									ck.errorf(x.R.ExprPos(), "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", st.Name)
									break
								}
							}
						}
					}
				}
			case *syntax.LetStmt:
				// `let p = s.field;` with no explicit `: &mut _` reborrow and non-wildcard binding
				if ls := x; ls.Init != nil && ls.Type == nil {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok && !ip.ByRef && ip.Name != "_" {
						if fe, ok := r3UnparenExpr(ls.Init).(*syntax.FieldExpr); ok {
							if pe, ok := r3UnparenExpr(fe.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
								if st := varDropStruct[pe.Path.Segments[0].Name]; st != nil {
									if fieldIsNonCopy(st, fe.Name, -1) {
										ck.errorf(fe.Pos, "E0509", "cannot move out of type `%s`, which implements the `Drop` trait", st.Name)
									}
								}
							}
						}
					}
				}
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 11. E0594: cannot assign behind `&` iterator item or to captured var in `Fn` closure

func (ck *checker) r3CheckImmutAssignE0594(f *syntax.File, idx *ncCrateIndex) {
	// Index `impl Iterator for T { type Item = ... }` -> whether Item is `&T` (immutable ref).
	iterImmutRef := map[string]bool{}
	// Index methods `impl T { fn m(...) -> RetTy }` -> RetTy name.
	methodRetTy := map[string]string{}
	// Index functions with `Fn(...)` parameter bounds: fnName -> paramIdx -> true.
	fnParamRequiresFn := map[string]map[int]bool{}

	hasOnlyFnBound := func(bs []syntax.Bound) bool {
		hasFn := false
		for _, b := range bs {
			name := r3LastSegName(b.Trait)
			if name == "Fn" {
				hasFn = true
			} else if name == "FnMut" || name == "FnOnce" {
				return false
			}
		}
		return hasFn
	}

	recordFnParams := func(fn *syntax.FnItem) {
		if !ck.in.cfgAttrs(fn.Attrs) {
			return
		}
		fnOnlyTyParams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam && hasOnlyFnBound(gp.Bounds) {
				fnOnlyTyParams[gp.Name] = true
			}
		}
		for _, wp := range fn.Sig.Generics.Where {
			if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
				if hasOnlyFnBound(wp.Bounds) {
					fnOnlyTyParams[pt.Path.Segments[0].Name] = true
				}
			}
		}
		for pi, p := range fn.Sig.Params {
			t := r3StripParensType(p.Type)
			isFn := false
			switch pt := t.(type) {
			case *syntax.PathType:
				if pt.Path != nil && len(pt.Path.Segments) == 1 && fnOnlyTyParams[pt.Path.Segments[0].Name] {
					isFn = true
				}
			case *syntax.ImplTraitType:
				if hasOnlyFnBound(pt.Bounds) {
					isFn = true
				}
			case *syntax.RefType:
				if dt, ok := r3StripParensType(pt.Elem).(*syntax.DynTraitType); ok && hasOnlyFnBound(dt.Bounds) {
					isFn = true
				}
			}
			if isFn {
				if fnParamRequiresFn[fn.Name] == nil {
					fnParamRequiresFn[fn.Name] = map[int]bool{}
				}
				fnParamRequiresFn[fn.Name][pi] = true
			}
		}
	}

	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.FnItem:
			recordFnParams(x)
		case *syntax.ImplItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			selfName := ""
			if pt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok {
				selfName = r3LastSegName(pt.Path)
			}
			if x.Trait != nil && r3LastSegName(x.Trait) == "Iterator" && selfName != "" {
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Name == "Item" && ta.Type != nil {
						if rt, ok := r3StripParensType(ta.Type).(*syntax.RefType); ok && !rt.Mut {
							iterImmutRef[selfName] = true
						}
					}
				}
			} else if x.Trait == nil && selfName != "" {
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					if fn, ok := sub.(*syntax.FnItem); ok && fn.Sig.Ret != nil {
						if pt, ok := r3StripParensType(fn.Sig.Ret).(*syntax.PathType); ok {
							methodRetTy[selfName+"::"+fn.Name] = r3LastSegName(pt.Path)
						}
					}
				}
			}
		}
		return true
	})

	// Helper: check if `for pat in iter` yields `&T` (immutable reference).
	iterYieldsImmutRef := func(iter syntax.Expr) bool {
		iter = r3UnparenExpr(iter)
		if re, ok := iter.(*syntax.RefExpr); ok {
			iter = r3UnparenExpr(re.X)
		}
		switch x := iter.(type) {
		case *syntax.CallExpr:
			if pe, ok := r3UnparenExpr(x.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
				last := pe.Path.Segments[len(pe.Path.Segments)-1]
				if (last.Name == "empty" || last.Name == "once" || last.Name == "repeat") && last.Args != nil && len(last.Args.Args) == 1 {
					if rt, ok := r3StripParensType(last.Args.Args[0].Type).(*syntax.RefType); ok && !rt.Mut {
						return true
					}
				}
			}
		case *syntax.MethodCallExpr:
			if pe, ok := r3UnparenExpr(x.Recv).(*syntax.PathExpr); ok {
				if retTy := methodRetTy[r3LastSegName(pe.Path)+"::"+x.Method]; retTy != "" && iterImmutRef[retTy] {
					return true
				}
			}
		}
		return false
	}

	// Walk all function bodies for both E0594 patterns.
	ck.r3WalkExpanded(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || fn.Body == nil || !ck.in.cfgAttrs(fn.Attrs) {
			return true
		}
		// (a) `for item in <immut-ref-iter> { *item = ...; }`
		visitSyntax(fn.Body, func(node any) bool {
			fe, ok := node.(*syntax.ForExpr)
			if !ok {
				return true
			}
			ip, ok := fe.Pat.(*syntax.IdentPat)
			if !ok || ip.Name == "_" || !iterYieldsImmutRef(fe.Iter) {
				return true
			}
			itemName := ip.Name
			visitSyntax(fe.Body, func(bn any) bool {
				ae, ok := bn.(*syntax.AssignExpr)
				if !ok {
					return true
				}
				if ue, ok := r3UnparenExpr(ae.L).(*syntax.UnaryExpr); ok && ue.Op == "*" {
					if pe, ok := r3UnparenExpr(ue.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == itemName {
						ck.errorf(ae.Pos, "E0594", "cannot assign to `*%s`, which is behind a `&` reference", itemName)
					}
				}
				return true
			})
			return true
		})

		// (b) Closure passed to `Fn(...)` parameter that assigns to a captured outer local.
		// Collect outer locals declared in fn (excluding raw pointers).
		outerLocals := map[string]bool{}
		for _, p := range fn.Sig.Params {
			if _, isPtr := r3StripParensType(p.Type).(*syntax.PtrType); isPtr {
				continue
			}
			visitSyntax(p.Pat, func(pn any) bool {
				if ip, ok := pn.(*syntax.IdentPat); ok && ip.Name != "_" {
					outerLocals[ip.Name] = true
				}
				return true
			})
		}
		visitSyntax(fn.Body, func(node any) bool {
			if ls, ok := node.(*syntax.LetStmt); ok {
				if _, isPtr := r3StripParensType(ls.Type).(*syntax.PtrType); isPtr {
					return true
				}
				visitSyntax(ls.Pat, func(pn any) bool {
					if ip, ok := pn.(*syntax.IdentPat); ok && ip.Name != "_" {
						outerLocals[ip.Name] = true
					}
					return true
				})
			}
			return true
		})

		visitSyntax(fn.Body, func(node any) bool {
			ce, ok := node.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
				return true
			}
			reqMap := fnParamRequiresFn[pe.Path.Segments[0].Name]
			if len(reqMap) == 0 {
				return true
			}
			for ai, arg := range ce.Args {
				if !reqMap[ai] {
					continue
				}
				cl, ok := r3UnparenExpr(arg).(*syntax.ClosureExpr)
				if !ok {
					continue
				}
				clLocals := map[string]bool{}
				for _, cp := range cl.Params {
					visitSyntax(cp.Pat, func(pn any) bool {
						if ip, ok := pn.(*syntax.IdentPat); ok {
							clLocals[ip.Name] = true
						}
						return true
					})
				}
				visitSyntax(cl.Body, func(bn any) bool {
					if _, isFn := bn.(*syntax.FnItem); isFn {
						return false
					}
					if _, isCl := bn.(*syntax.ClosureExpr); isCl && bn != cl {
						return false
					}
					if ls, ok := bn.(*syntax.LetStmt); ok {
						visitSyntax(ls.Pat, func(pn any) bool {
							if ip, ok := pn.(*syntax.IdentPat); ok {
								clLocals[ip.Name] = true
							}
							return true
						})
					}
					return true
				})
				visitSyntax(cl.Body, func(bn any) bool {
					if _, isFn := bn.(*syntax.FnItem); isFn {
						return false
					}
					if _, isCl := bn.(*syntax.ClosureExpr); isCl && bn != cl {
						return false
					}
					ae, ok := bn.(*syntax.AssignExpr)
					if !ok {
						return true
					}
					lhs := r3UnparenExpr(ae.L)
					for {
						if fe, ok := lhs.(*syntax.FieldExpr); ok {
							lhs = r3UnparenExpr(fe.X)
							continue
						}
						break
					}
					if lpe, ok := lhs.(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 {
						vname := lpe.Path.Segments[0].Name
						if outerLocals[vname] && !clLocals[vname] {
							ck.errorf(ae.L.ExprPos(), "E0594", "cannot assign to `%s`, as it is a captured variable in a `Fn` closure", vname)
						}
					}
					return true
				})
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 12. E0382: remaining high-precision use-after-move rules

func (ck *checker) r3CheckMoveExtraE0382(f *syntax.File, idx *ncCrateIndex) {
	// Index traits and their associated types / Copy bounds / method return assoc types.
	traitAssocHasCopy := map[string]bool{}     // "Trait::Assoc" -> true
	traitMethodRetAssoc := map[string]string{} // methodName -> "Trait::Assoc"
	// Index functions whose param 0 has `FnOnce` only (not Fn/FnMut) and returns same type param.
	fnOncePassThrough := map[string]bool{}
	// Index structs with unsatisfiable `Copy` impl `where S<T>: Tr<Out = T>` where `impl<U> Tr for U { type Out = U; }`.
	identityBlanketTraits := map[string]string{} // traitName -> assocName where `impl<T> Tr for T { type Out = T; }`
	unsatCopyStructs := map[string]bool{}
	// Index trait methods with generic blanket impl `impl<T, U> Trait<U> for T { fn m(v: U) }` alongside concrete impl.
	blanketGenericTraitMethod := map[string]bool{} // methodName -> true
	// Index functions that take arg by value (generic T or non-ref param).
	byValueFn := map[string]bool{"drop": true}

	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.TraitItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			assocNames := map[string]bool{}
			traitImpliesCopy := func(b syntax.Bound) bool {
				tn := r3LastSegName(b.Trait)
				if tn == "Copy" {
					return true
				}
				if tn == "" {
					return false
				}
				seen := map[string]bool{}
				queue := []string{tn}
				for len(queue) > 0 {
					cur := queue[0]
					queue = queue[1:]
					if seen[cur] {
						continue
					}
					seen[cur] = true
					if tr := idx.traits[cur]; tr != nil {
						for _, sup := range tr.Supertraits {
							sn := r3LastSegName(sup.Trait)
							if sn == "Copy" {
								return true
							}
							if sn != "" && !seen[sn] {
								queue = append(queue, sn)
							}
						}
					} else {
						// Bound on an external/submodule trait not in this file's AST may imply Copy (e.g. `traits::UInt: Copy`).
						return true
					}
				}
				return false
			}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok {
					assocNames[ta.Name] = true
					for _, b := range ta.Bounds {
						if traitImpliesCopy(b) {
							traitAssocHasCopy[x.Name+"::"+ta.Name] = true
						}
					}
				}
			}
			for _, wp := range x.Generics.Where {
				if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" {
					for _, b := range wp.Bounds {
						if traitImpliesCopy(b) {
							traitAssocHasCopy[x.Name+"::"+pt.Path.Segments[1].Name] = true
						}
					}
				}
			}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				if fn, ok := sub.(*syntax.FnItem); ok && fn.Sig.Ret != nil {
					if pt, ok := r3StripParensType(fn.Sig.Ret).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 2 {
						if pt.Path.Segments[0].Name == "Self" && assocNames[pt.Path.Segments[1].Name] {
							traitMethodRetAssoc[fn.Name] = x.Name + "::" + pt.Path.Segments[1].Name
						}
					}
				}
			}
		case *syntax.ImplItem:
			if !ck.in.cfgAttrs(x.Attrs) || x.Trait == nil {
				return true
			}
			trName := r3LastSegName(x.Trait)
			// Check identity blanket impl: `impl<T> Tr for T { type Out = T; }`
			if pt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
				sp := pt.Path.Segments[0].Name
				isParam := false
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam && gp.Name == sp {
						isParam = true
						break
					}
				}
				if isParam {
					for _, sub := range ck.r3ExpandedItems(x.Items) {
						if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Type != nil {
							if rpt, ok := r3StripParensType(ta.Type).(*syntax.PathType); ok && len(rpt.Path.Segments) == 1 && rpt.Path.Segments[0].Name == sp {
								identityBlanketTraits[trName] = ta.Name
							}
						}
						if fn, ok := sub.(*syntax.FnItem); ok && len(fn.Sig.Params) == 1 {
							if ppt, ok := r3StripParensType(fn.Sig.Params[0].Type).(*syntax.PathType); ok && len(ppt.Path.Segments) == 1 {
								for _, gp := range x.Generics.Params {
									if gp.Kind == syntax.TypeParam && gp.Name == ppt.Path.Segments[0].Name {
										blanketGenericTraitMethod[fn.Name] = true
									}
								}
							}
						}
					}
				}
			}
		case *syntax.FnItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			if len(x.Sig.Params) == 1 {
				if pt, ok := r3StripParensType(x.Sig.Params[0].Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
					pName := pt.Path.Segments[0].Name
					for _, gp := range x.Sig.Generics.Params {
						if gp.Kind == syntax.TypeParam && gp.Name == pName {
							byValueFn[x.Name] = true
							hasFnOnce, hasFnOrMut := false, false
							for _, b := range gp.Bounds {
								bn := r3LastSegName(b.Trait)
								if bn == "FnOnce" {
									hasFnOnce = true
								} else if bn == "Fn" || bn == "FnMut" {
									hasFnOrMut = true
								}
							}
							if hasFnOnce && !hasFnOrMut && x.Sig.Ret != nil {
								if rpt, ok := r3StripParensType(x.Sig.Ret).(*syntax.PathType); ok && len(rpt.Path.Segments) == 1 && rpt.Path.Segments[0].Name == pName {
									fnOncePassThrough[x.Name] = true
								}
							}
						}
					}
				}
			}
		}
		return true
	})

	// Detect unsatisfiable `impl<T> Copy for S<T> where S<T>: Tr<Out = T>` when `Tr` is identity blanket.
	ck.r3WalkExpanded(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || im.Trait == nil || r3LastSegName(im.Trait) != "Copy" || !ck.in.cfgAttrs(im.Attrs) {
			return true
		}
		spt, ok := r3StripParensType(im.SelfTy).(*syntax.PathType)
		if !ok || spt.Path == nil || len(spt.Path.Segments) == 0 {
			return true
		}
		sName := r3LastSegName(spt.Path)
		for _, wp := range im.Generics.Where {
			wpt, ok := r3StripParensType(wp.Type).(*syntax.PathType)
			if !ok || r3LastSegName(wpt.Path) != sName {
				continue
			}
			for _, b := range wp.Bounds {
				trName := r3LastSegName(b.Trait)
				idAssoc := identityBlanketTraits[trName]
				if idAssoc == "" || b.Trait == nil || len(b.Trait.Segments) == 0 {
					continue
				}
				args := b.Trait.Segments[len(b.Trait.Segments)-1].Args
				if args == nil {
					continue
				}
				for _, ga := range args.Args {
					if ga.AssocName == idAssoc && ga.Type != nil {
						if gpt, ok := r3StripParensType(ga.Type).(*syntax.PathType); ok && len(gpt.Path.Segments) == 1 && gpt.Path.Segments[0].Name != sName {
							unsatCopyStructs[sName] = true
						}
					}
				}
			}
		}
		return true
	})

	// Count by-value uses of `vname` in a simple expression (not behind `&`/`&mut` unless `&{vname}`).
	var countValueUses func(e syntax.Expr, vname string, inRef bool) []syntax.Pos
	countValueUses = func(e syntax.Expr, vname string, inRef bool) []syntax.Pos {
		if e == nil {
			return nil
		}
		switch x := e.(type) {
		case *syntax.PathExpr:
			if !inRef && x.Path != nil && !x.Path.Global && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == vname {
				return []syntax.Pos{x.Path.Pos}
			}
		case *syntax.BlockExpr:
			// A block `{ vname }` evaluates by value even inside `&{ vname }`!
			var out []syntax.Pos
			for _, st := range x.Stmts {
				if es, ok := st.(*syntax.ExprStmt); ok {
					out = append(out, countValueUses(es.Expr, vname, false)...)
				} else if ls, ok := st.(*syntax.LetStmt); ok {
					out = append(out, countValueUses(ls.Init, vname, false)...)
				}
			}
			return out
		case *syntax.RefExpr:
			// `&vname` borrows, but `&{vname}` moves!
			if _, isBlk := r3UnparenExpr(x.X).(*syntax.BlockExpr); isBlk {
				return countValueUses(x.X, vname, false)
			}
			return countValueUses(x.X, vname, true)
		case *syntax.TupleExpr:
			var out []syntax.Pos
			for _, el := range x.Elems {
				out = append(out, countValueUses(el, vname, inRef)...)
			}
			return out
		case *syntax.BinaryExpr:
			switch x.Op {
			case "==", "!=", "<", "<=", ">", ">=":
				// Comparisons borrow both operands; they never move.
				return nil
			}
			return append(countValueUses(x.L, vname, false), countValueUses(x.R, vname, false)...)
		case *syntax.CallExpr:
			var out []syntax.Pos
			out = append(out, countValueUses(x.Fn, vname, false)...)
			for _, a := range x.Args {
				out = append(out, countValueUses(a, vname, false)...)
			}
			return out
		case *syntax.ParenExpr:
			return countValueUses(x.X, vname, inRef)
		case *syntax.TryExpr:
			return countValueUses(x.X, vname, false)
		}
		return nil
	}

	// Check each function body.
	ck.r3WalkExpanded(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || fn.Body == nil || !ck.in.cfgAttrs(fn.Attrs) {
			return true
		}

		// Collect Copy-bounded type params and per-param trait bounds in this fn.
		copyParams := map[string]bool{}
		nonCopyTyParams := map[string]bool{}
		tyParamTraits := map[string][]string{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind != syntax.TypeParam {
				continue
			}
			isCopy := false
			for _, b := range gp.Bounds {
				bn := r3LastSegName(b.Trait)
				if bn == "Copy" {
					isCopy = true
				}
				if bn != "" {
					tyParamTraits[gp.Name] = append(tyParamTraits[gp.Name], bn)
				}
			}
			if isCopy {
				copyParams[gp.Name] = true
			} else {
				nonCopyTyParams[gp.Name] = true
			}
		}
		assocHasCopyWhere := map[string]bool{}
		for _, wp := range fn.Sig.Generics.Where {
			for _, b := range wp.Bounds {
				bn := r3LastSegName(b.Trait)
				if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && bn != "" {
					tyParamTraits[pt.Path.Segments[0].Name] = append(tyParamTraits[pt.Path.Segments[0].Name], bn)
				}
				if bn == "Copy" {
					if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok {
						if len(pt.Path.Segments) == 1 {
							copyParams[pt.Path.Segments[0].Name] = true
							delete(nonCopyTyParams, pt.Path.Segments[0].Name)
						} else {
							assocHasCopyWhere[r3LastSegName(pt.Path)] = true
						}
					}
				}
			}
		}

		// Track non-Copy associated-type params (`x: T::Assoc`), non-Copy typarams for closure captures, and `&mut` params.
		nonCopyVars := map[string]bool{}
		closureNonCopyVars := map[string]bool{}
		mutRefParams := map[string]bool{}
		for _, p := range fn.Sig.Params {
			ip, ok := p.Pat.(*syntax.IdentPat)
			if !ok || ip.Name == "_" || p.Type == nil {
				continue
			}
			t := r3StripParensType(p.Type)
			if rt, ok := t.(*syntax.RefType); ok && rt.Mut {
				mutRefParams[ip.Name] = true
			} else if pt, ok := t.(*syntax.PathType); ok && pt.Path != nil {
				if len(pt.Path.Segments) == 1 && nonCopyTyParams[pt.Path.Segments[0].Name] {
					closureNonCopyVars[ip.Name] = true
				} else if len(pt.Path.Segments) == 2 && nonCopyTyParams[pt.Path.Segments[0].Name] {
					// `x: T::Assoc` where neither T's bounding Trait::Assoc nor where-clause has Copy!
					tpName := pt.Path.Segments[0].Name
					assoc := pt.Path.Segments[1].Name
					if !assocHasCopyWhere[assoc] {
						hasCopy := false
						for _, tr := range tyParamTraits[tpName] {
							if traitAssocHasCopy[tr+"::"+assoc] {
								hasCopy = true
								break
							}
						}
						if !hasCopy {
							nonCopyVars[ip.Name] = true
						}
					}
				}
			}
		}

		// Check (a) `&mut` param moved inside loop via blanket-generic trait method (`Other::handle(value)`).
		if len(mutRefParams) > 0 && len(blanketGenericTraitMethod) > 0 {
			visitSyntax(fn.Body, func(node any) bool {
				var loopBody *syntax.BlockExpr
				switch l := node.(type) {
				case *syntax.ForExpr:
					loopBody = l.Body
				case *syntax.WhileExpr:
					loopBody = l.Body
				case *syntax.LoopExpr:
					loopBody = l.Body
				}
				if loopBody == nil {
					return true
				}
				visitSyntax(loopBody, func(ln any) bool {
					ce, ok := ln.(*syntax.CallExpr)
					if !ok {
						return true
					}
					pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
					if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 {
						return true
					}
					mname := r3LastSegName(pe.Path)
					if !blanketGenericTraitMethod[mname] {
						return true
					}
					for _, arg := range ce.Args {
						if ape, ok := r3UnparenExpr(arg).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && mutRefParams[ape.Path.Segments[0].Name] {
							ck.errorf(ape.Pos, "E0382", "use of moved value: `%s`", ape.Path.Segments[0].Name)
						}
					}
					return true
				})
				return true
			})
		}

		// Check (b) `for entry in fs::read_dir(...)? { ... entry? ... entry? ... }`
		visitSyntax(fn.Body, func(node any) bool {
			fe, ok := node.(*syntax.ForExpr)
			if !ok {
				return true
			}
			ip, ok := fe.Pat.(*syntax.IdentPat)
			if !ok || ip.Name == "_" {
				return true
			}
			iter := r3UnparenExpr(fe.Iter)
			if te, ok := iter.(*syntax.TryExpr); ok {
				iter = r3UnparenExpr(te.X)
			}
			isReadDir := false
			if ce, ok := iter.(*syntax.CallExpr); ok {
				if pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && r3LastSegName(pe.Path) == "read_dir" {
					isReadDir = true
				}
			}
			if !isReadDir {
				return true
			}
			entry := ip.Name
			moved := false
			for _, st := range fe.Body.Stmts {
				var tryUses []syntax.Pos
				ck.r3WalkExpanded(st, func(sn any) bool {
					if te, ok := sn.(*syntax.TryExpr); ok {
						if pe, ok := r3UnparenExpr(te.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == entry {
							tryUses = append(tryUses, pe.Pos)
						}
					}
					if me, ok := sn.(*syntax.MacroExpr); ok && me.Mac != nil && r3LastSegName(me.Mac.Path) == "dbg" {
						for ti := 0; ti+1 < len(me.Mac.Tokens); ti++ {
							if me.Mac.Tokens[ti].Kind == syntax.Ident && me.Mac.Tokens[ti].Text == entry && me.Mac.Tokens[ti+1].Text == "?" {
								tryUses = append(tryUses, me.Mac.Tokens[ti].Pos)
							}
						}
					}
					if ms, ok := sn.(*syntax.MacroStmt); ok && ms.Mac != nil && r3LastSegName(ms.Mac.Path) == "dbg" {
						for ti := 0; ti+1 < len(ms.Mac.Tokens); ti++ {
							if ms.Mac.Tokens[ti].Kind == syntax.Ident && ms.Mac.Tokens[ti].Text == entry && ms.Mac.Tokens[ti+1].Text == "?" {
								tryUses = append(tryUses, ms.Mac.Tokens[ti].Pos)
							}
						}
					}
					return true
				})
				if len(tryUses) > 0 {
					if moved {
						ck.errorf(tryUses[0], "E0382", "use of moved value: `%s`", entry)
						break
					}
					if len(tryUses) > 1 {
						ck.errorf(tryUses[1], "E0382", "use of moved value: `%s`", entry)
						break
					}
					moved = true
				}
			}
			return true
		})

		// Check (c)-(g) within blocks (expanded macros included!).
		var checkBlock func(b *syntax.BlockExpr, localNonCopy map[string]bool, fnOnceClosures map[string]bool)
		checkBlock = func(b *syntax.BlockExpr, localNonCopy map[string]bool, fnOnceClosures map[string]bool) {
			if b == nil {
				return
			}
			nc := map[string]bool{}
			for k, v := range localNonCopy {
				nc[k] = v
			}
			fo := map[string]bool{}
			for k, v := range fnOnceClosures {
				fo[k] = v
			}
			moved := map[string]bool{}
			foCalled := map[string]bool{}

			// Flatten macro statements into effective statement list.
			var stmts []syntax.Stmt
			for _, st := range b.Stmts {
				if ms, ok := st.(*syntax.MacroStmt); ok && ms.Mac != nil {
					if ex, ok := ck.in.g.macroCache[ms.Mac].(stmtExpansion); ok {
						if ex.expr != nil {
							stmts = append(stmts, &syntax.ExprStmt{Expr: ex.expr, Semi: ms.Semi})
						}
						stmts = append(stmts, ex.stmts...)
						continue
					}
				}
				stmts = append(stmts, st)
			}

			for _, st := range stmts {
				switch s := st.(type) {
				case *syntax.LetStmt:
					// `let _ = x;` does NOT move `x` in Rust unless `x` is a block/call/etc.
					isWildLet := false
					if _, isW := s.Pat.(*syntax.WildPat); isW {
						isWildLet = true
					}
					if s.Init != nil && !isWildLet {
						// Check for multiple value uses of any non-Copy var in initializer.
						for vname := range nc {
							uses := countValueUses(s.Init, vname, false)
							if len(uses) > 0 && moved[vname] {
								ck.errorf(uses[0], "E0382", "use of moved value: `%s`", vname)
							} else if len(uses) >= 2 {
								ck.errorf(uses[1], "E0382", "use of moved value: `%s`", vname)
							}
							if len(uses) > 0 {
								moved[vname] = true
							}
						}
					}
					ip, ok := s.Pat.(*syntax.IdentPat)
					if !ok || ip.Name == "_" || s.Init == nil {
						continue
					}
					// Shadowing `let x = ...` clears any moved state for outer `x`.
					delete(moved, ip.Name)
					delete(nc, ip.Name)
					delete(fo, ip.Name)
					delete(foCalled, ip.Name)
					init := r3UnparenExpr(s.Init)
					// 1. `let b = Box::new(...);` (for `&{b}` block-temp moves) or `S::<...>(...)` where S is unsatCopyStructs
					if ce, ok := init.(*syntax.CallExpr); ok {
						if pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
							last := r3LastSegName(pe.Path)
							owner := ""
							if len(pe.Path.Segments) >= 2 {
								owner = pe.Path.Segments[len(pe.Path.Segments)-2].Name
							}
							if owner == "Box" || unsatCopyStructs[last] || unsatCopyStructs[owner] {
								nc[ip.Name] = true
							}
							// `let c = to_fn_once(move || { ... nonCopyVar ... });`
							if fnOncePassThrough[last] && len(ce.Args) == 1 {
								if cl, ok := r3UnparenExpr(ce.Args[0]).(*syntax.ClosureExpr); ok && cl.Move {
									capturesNonCopy := false
									ck.r3WalkExpanded(cl.Body, func(cn any) bool {
										switch cnode := cn.(type) {
										case *syntax.PathExpr:
											if cnode.Path != nil && len(cnode.Path.Segments) == 1 {
												vn := cnode.Path.Segments[0].Name
												if nc[vn] || closureNonCopyVars[vn] {
													capturesNonCopy = true
												}
											}
										case *syntax.MacroStmt:
											if cnode.Mac != nil {
												for _, tok := range cnode.Mac.Tokens {
													if tok.Kind == syntax.Ident && (nc[tok.Text] || closureNonCopyVars[tok.Text]) {
														capturesNonCopy = true
													}
												}
											}
										case *syntax.MacroExpr:
											if cnode.Mac != nil {
												for _, tok := range cnode.Mac.Tokens {
													if tok.Kind == syntax.Ident && (nc[tok.Text] || closureNonCopyVars[tok.Text]) {
														capturesNonCopy = true
													}
												}
											}
										}
										return true
									})
									if capturesNonCopy {
										fo[ip.Name] = true
									}
								}
							}
						}
					}
					// 2. `let g1 = beta.gamma();` where `gamma` returns non-Copy associated type
					if mc, ok := init.(*syntax.MethodCallExpr); ok {
						if key := traitMethodRetAssoc[mc.Method]; key != "" && !traitAssocHasCopy[key] {
							assoc := key[strings.Index(key, "::")+2:]
							if !assocHasCopyWhere[assoc] {
								nc[ip.Name] = true
							}
						}
					}
				case *syntax.ExprStmt:
					e := r3UnparenExpr(s.Expr)
					// Unwrap MacroExpr
					if me, ok := e.(*syntax.MacroExpr); ok && me.Mac != nil {
						if ex, ok := ck.in.g.macroCache[me.Mac].(syntax.Expr); ok && ex != nil {
							e = r3UnparenExpr(ex)
						}
					}
					if blk, ok := e.(*syntax.BlockExpr); ok {
						// Check if this block is a simple `{ v }` expression (moves `v`!) vs a multi-stmt block.
						if len(blk.Stmts) == 1 {
							if es0, ok := blk.Stmts[0].(*syntax.ExprStmt); ok && !es0.Semi {
								for vname := range nc {
									uses := countValueUses(es0.Expr, vname, false)
									if len(uses) > 0 && moved[vname] {
										ck.errorf(uses[0], "E0382", "use of moved value: `%s`", vname)
									} else if len(uses) >= 2 {
										ck.errorf(uses[1], "E0382", "use of moved value: `%s`", vname)
									}
									if len(uses) > 0 {
										moved[vname] = true
									}
								}
								continue
							}
						}
						checkBlock(blk, nc, fo)
						continue
					}
					// Pure assignment `x = rhs` re-initializes `x`!
					if ae, ok := e.(*syntax.AssignExpr); ok && ae.Op == "=" {
						if lpe, ok := r3UnparenExpr(ae.L).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 {
							delete(moved, lpe.Path.Segments[0].Name)
							delete(foCalled, lpe.Path.Segments[0].Name)
						}
						continue
					}
					// Check FnOnce closure repeated call `c(); c();`
					if ce, ok := e.(*syntax.CallExpr); ok {
						if pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
							cname := pe.Path.Segments[0].Name
							if fo[cname] {
								if foCalled[cname] {
									ck.errorf(pe.Pos, "E0382", "use of moved value: `%s`", cname)
								}
								foCalled[cname] = true
							}
						}
					}
					// Check non-Copy variable value uses (including `(x, x)`, `a(g1) + a(g1)`, `drop(t); drop(t);`, `drop(&{b}); {b}`)
					for vname := range nc {
						uses := countValueUses(e, vname, false)
						if len(uses) > 0 && moved[vname] {
							ck.errorf(uses[0], "E0382", "use of moved value: `%s`", vname)
						} else if len(uses) >= 2 {
							ck.errorf(uses[1], "E0382", "use of moved value: `%s`", vname)
						}
						if len(uses) > 0 {
							moved[vname] = true
						}
					}
				}
			}
		}
		checkBlock(fn.Body, nonCopyVars, nil)
		return true
	})
}

// ---------------------------------------------------------------------------
// Phase 2A: Non-lifetime noncode rules (macro/parser/attr/lint/misc)
// ---------------------------------------------------------------------------

// 13. Fn > 65535 args & bare `...` varargs outside extern blocks
func (ck *checker) r3CheckFnLimitsAndVarargs(f *syntax.File) {
	var walk func(items []syntax.Item, inExtern bool)
	walk = func(items []syntax.Item, inExtern bool) {
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.FnItem:
				if len(x.Sig.Params) > 65535 {
					ck.errorf(x.Pos, "", "function can not have more than 65535 arguments")
				}
				if !inExtern && x.Sig.Variadic && x.Sig.VarArgs == nil {
					ck.errorf(x.Pos, "", "missing pattern for `...` argument")
				}
				if x.Body != nil {
					visitSyntax(x.Body, func(n any) bool {
						if is, ok := n.(*syntax.ItemStmt); ok {
							walk([]syntax.Item{is.Item}, false)
						}
						return true
					})
				}
			case *syntax.ModItem:
				if x.Inline {
					walk(x.Items, false)
				}
			case *syntax.TraitItem:
				walk(x.Items, false)
			case *syntax.ImplItem:
				walk(x.Items, false)
			case *syntax.ExternBlockItem:
				walk(x.Items, true)
			}
		}
	}
	walk(f.Items, false)
}

//  14. Key-value attr macro scope & arity, #[cfg_attr(true, unknown)], #[derive(a(...))] post-expansion,
//     `macro_rules! {}` missing name, `$crate` reserved ident
var r3BuiltinKeyValMacros = map[string]bool{
	"stringify": true, "concat": true, "include_str": true, "include_bytes": true,
	"env": true, "option_env": true, "file": true, "line": true, "column": true,
	"module_path": true, "cfg": true, "format_args": true, "compile_error": true,
	"concat_idents": true, "concat_bytes": true,
}

var r3KnownBuiltinAttrs = map[string]bool{
	"inline": true, "cold": true, "allow": true, "warn": true, "deny": true,
	"forbid": true, "expect": true, "deprecated": true, "doc": true, "cfg": true,
	"cfg_attr": true, "derive": true, "repr": true, "test": true, "ignore": true,
	"should_panic": true, "bench": true, "must_use": true, "non_exhaustive": true,
	"no_mangle": true, "export_name": true, "link_section": true, "link": true,
	"link_name": true, "used": true, "track_caller": true, "target_feature": true,
	"automatically_derived": true, "macro_use": true, "macro_export": true,
	"path": true, "no_std": true, "no_core": true, "no_main": true,
	"crate_type": true, "crate_name": true, "feature": true, "recursion_limit": true,
	"type_length_limit": true, "windows_subsystem": true, "global_allocator": true,
	"panic_handler": true, "alloc_error_handler": true, "default": true,
	"proc_macro": true, "proc_macro_derive": true, "proc_macro_attribute": true,
	"diagnostic": true, "unstable": true, "stable": true, "lang": true,
	"start": true, "fundamental": true, "may_dangle": true, "marker": true,
	"structural_match": true, "naked": true, "optimize": true, "sanitize": true,
	"coverage": true, "debugger_visualizer": true, "instruction_set": true,
	"patchable_function_entry": true, "align": true, "no_builtins": true,
	"no_implicit_prelude": true, "plugin": true, "register_tool": true,
	"collapse_debuginfo": true, "force_target_feature": true, "ffi_pure": true,
	"ffi_const": true, "thread_local": true, "no_link": true, "link_ordinal": true,
	"export_stable": true, "simd_test": true, "test_case": true, "rustc_main": true,
	"cfg_accessible": true, "cfg_eval": true, "derive_const": true,
	"const_trait": true, "do_not_recommend": true, "on_unimplemented": true,
	"recursion_limit_attr": true, "no_implicit_alloc": true, "allocator": true,
	"default_lib_allocator": true, "needs_allocator": true, "needs_panic_runtime": true,
	"panic_runtime": true, "profiler_runtime": true, "compiler_builtins": true,
	"unwind": true, "ffi_returns_twice": true, "no_sanitize": true,
	"no_coverage": true, "off": true, "must_not_suspend": true,
	"omit_gdb_pretty_printer_section": true, "debugger_natvis_file": true,
	"loop_match": true, "const_continue": true, "coroutine": true,
	"pin_v2": true, "pointee": true, "coinductive": true,
}

func r3MacroRequiresArgs(mr *syntax.MacroRulesItem) bool {
	if mr == nil || len(mr.Rules) == 0 {
		return false
	}
	for _, r := range mr.Rules {
		if len(r.Matcher) == 0 {
			return false
		}
		// If matcher starts with `$( ... )*` or `$( ... )?`, empty tokens may match.
		if len(r.Matcher) >= 2 && r.Matcher[0].Text == "$" && r.Matcher[1].Text == "(" {
			return false
		}
	}
	return true
}

func (ck *checker) r3CheckAttrMacroScopeAndShape(f *syntax.File, idx *ncCrateIndex) {
	// Collect crate-level macro_export or imported macro names so we don't false-positive.
	importedNames := map[string]bool{}
	ck.r3WalkExpanded(f, func(n any) bool {
		if ui, ok := n.(*syntax.UseItem); ok && ui.Tree != nil {
			ncCollectUseLeaves(ui.Tree, importedNames)
		}
		return true
	})

	checkAttrList := func(attrs []syntax.Attr, visibleMacros map[string]*syntax.MacroRulesItem, hasDerive bool) {
		for _, a := range attrs {
			// (a) Key-value macro call `#[attr = mac!(...)]`
			if len(a.Tokens) >= 4 && a.Tokens[0].Text == "=" && a.Tokens[1].Kind == syntax.Ident && a.Tokens[2].Text == "!" {
				mname := a.Tokens[1].Text
				if !r3BuiltinKeyValMacros[mname] && !stdPreludeMacros[mname] && !ncBuiltinMacros[mname] && !importedNames[mname] {
					mr := visibleMacros[mname]
					if mr == nil {
						if ck.closedCrate() && ck.hasRootMain() && ck.in.g.main.Root.Macros[mname] == nil && !ck.hasMacroInScope(mname) {
							ck.errorf(a.Tokens[1].Pos, "", "cannot find macro `%s` in this scope", mname)
						}
					} else {
						// Check empty invocation `mac!()` when all rules require >= 1 token.
						if len(a.Tokens) == 5 && (a.Tokens[3].Text == "(" && a.Tokens[4].Text == ")" ||
							a.Tokens[3].Text == "[" && a.Tokens[4].Text == "]" ||
							a.Tokens[3].Text == "{" && a.Tokens[4].Text == "}") {
							if r3MacroRequiresArgs(mr) {
								ck.errorf(a.Tokens[3].Pos, "", "unexpected end of macro invocation")
							}
						}
					}
				}
			}
			// (b) `#[derive(a(...))]` post-macro-expansion
			if a.Path == "derive" && len(a.Tokens) >= 2 {
				for i := 0; i+1 < len(a.Tokens); i++ {
					if a.Tokens[i].Kind == syntax.Ident && a.Tokens[i+1].Text == "(" {
						ck.errorf(a.Tokens[i].Pos, "", "traits in `#[derive(...)]` don't accept arguments")
						break
					}
				}
			}
			// (c) `#[cfg_attr(true, unknown)]` (or already-expanded `#[unknown]` from cfg_attr!) post-macro-expansion
			if a.Path == "cfg_attr" && ck.closedCrate() && !hasDerive && len(a.Tokens) >= 3 {
				// Strip outer parens if present
				toks := a.Tokens
				if len(toks) >= 2 && toks[0].Text == "(" && toks[len(toks)-1].Text == ")" {
					toks = toks[1 : len(toks)-1]
				}
				if len(toks) == 3 && toks[0].Kind == syntax.Ident && toks[0].Text == "true" && toks[1].Text == "," && toks[2].Kind == syntax.Ident {
					aname := toks[2].Text
					if !r3KnownBuiltinAttrs[aname] && !strings.HasPrefix(aname, "rustc_") && !importedNames[aname] && idx.macros[aname] == nil {
						ck.errorf(toks[2].Pos, "", "cannot find attribute `%s` in this scope", aname)
					}
				}
			} else if a.NamePos.Line > 0 && ck.closedCrate() && !hasDerive && !strings.Contains(a.Path, "::") {
				// Attribute produced by expanding `#[cfg_attr(cond, attr)]`!
				aname := a.Path
				if !r3KnownBuiltinAttrs[aname] && !strings.HasPrefix(aname, "rustc_") && !importedNames[aname] && idx.macros[aname] == nil {
					ck.errorf(a.NamePos, "", "cannot find attribute `%s` in this scope", aname)
				}
			}
		}
	}

	cloneMacros := func(m map[string]*syntax.MacroRulesItem) map[string]*syntax.MacroRulesItem {
		out := make(map[string]*syntax.MacroRulesItem, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out
	}

	// Walk blocks checking BlockExpr.Attrs and local macro_rules! scope.
	var walkBlock func(b *syntax.BlockExpr, parentMacros map[string]*syntax.MacroRulesItem)
	var walkItems func(items []syntax.Item, parentMacros map[string]*syntax.MacroRulesItem) map[string]*syntax.MacroRulesItem

	walkBlock = func(b *syntax.BlockExpr, parentMacros map[string]*syntax.MacroRulesItem) {
		if b == nil {
			return
		}
		vis := cloneMacros(parentMacros)
		checkAttrList(b.Attrs, vis, false)
		for _, st := range b.Stmts {
			switch s := st.(type) {
			case *syntax.ItemStmt:
				switch sub := s.Item.(type) {
				case *syntax.MacroRulesItem:
					vis[sub.Name] = sub
				default:
					walkItems([]syntax.Item{s.Item}, vis)
				}
			case *syntax.ExprStmt:
				visitSyntax(s.Expr, func(en any) bool {
					if blk, ok := en.(*syntax.BlockExpr); ok && blk != b {
						walkBlock(blk, vis)
						return false
					}
					return true
				})
			case *syntax.LetStmt:
				if s.Init != nil {
					visitSyntax(s.Init, func(en any) bool {
						if blk, ok := en.(*syntax.BlockExpr); ok {
							walkBlock(blk, vis)
							return false
						}
						return true
					})
				}
			}
		}
	}

	walkItems = func(items []syntax.Item, parentMacros map[string]*syntax.MacroRulesItem) map[string]*syntax.MacroRulesItem {
		vis := cloneMacros(parentMacros)
		for _, it := range ck.r3ExpandedItems(items) {
			attrs := itemAttrs(it)
			checkAttrList(attrs, vis, ncHasAttr(attrs, "derive"))
			switch x := it.(type) {
			case *syntax.MacroRulesItem:
				vis[x.Name] = x
			case *syntax.FnItem:
				if x.Name == "$crate" {
					ck.errorf(x.Pos, "", "expected identifier, found reserved identifier `$crate`")
				}
				walkBlock(x.Body, vis)
			case *syntax.StructItem:
				if x.Name == "$crate" {
					ck.errorf(x.Pos, "", "expected identifier, found reserved identifier `$crate`")
				}
			case *syntax.EnumItem:
				if x.Name == "$crate" {
					ck.errorf(x.Pos, "", "expected identifier, found reserved identifier `$crate`")
				}
			case *syntax.TraitItem:
				if x.Name == "$crate" {
					ck.errorf(x.Pos, "", "expected identifier, found reserved identifier `$crate`")
				}
				walkItems(x.Items, vis)
			case *syntax.ImplItem:
				walkItems(x.Items, vis)
			case *syntax.TypeAliasItem:
				if x.Name == "$crate" {
					ck.errorf(x.Pos, "", "expected identifier, found reserved identifier `$crate`")
				}
			case *syntax.ConstItem:
				if x.Name == "$crate" {
					ck.errorf(x.Pos, "", "expected identifier, found reserved identifier `$crate`")
				}
			case *syntax.StaticItem:
				if x.Name == "$crate" {
					ck.errorf(x.Pos, "", "expected identifier, found reserved identifier `$crate`")
				}
			case *syntax.UseItem:
				var checkUse func(t *syntax.UseTree)
				checkUse = func(t *syntax.UseTree) {
					if t == nil {
						return
					}
					if t.Rename == "$crate" {
						ck.errorf(t.Pos, "", "expected identifier, found reserved identifier `$crate`")
					}
					if len(t.Path) == 1 && t.Path[0] == "$crate" && !t.Glob && len(t.Children) == 0 && t.Rename == "" {
						ck.errorf(t.Pos, "", "imports need to be explicitly named")
					}
					for _, ch := range t.Children {
						checkUse(ch)
					}
				}
				checkUse(x.Tree)
			case *syntax.ModItem:
				if x.Name == "$crate" {
					ck.errorf(x.Pos, "", "expected identifier, found reserved identifier `$crate`")
				}
				if x.Inline {
					checkAttrList(x.InnerAttrs, vis, false)
					subVis := walkItems(x.Items, vis)
					if ncHasAttr(x.Attrs, "macro_use") {
						for k, v := range subVis {
							vis[k] = v
						}
					}
				}
			case *syntax.MacroItem:
				if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) == 1 && x.Mac.Path.Segments[0].Name == "macro_rules" && vis["macro_rules"] == nil && idx.macros["macro_rules"] == nil {
					ck.errorf(x.Mac.Pos, "", "cannot find macro `macro_rules` in this scope")
				}
			}
		}
		return vis
	}

	// Check crate-level inner attrs before any items (no macros defined yet!).
	emptyMacros := map[string]*syntax.MacroRulesItem{}
	checkAttrList(f.Attrs, emptyMacros, false)
	walkItems(f.Items, emptyMacros)
}

// 15. Macro context & parser/expansion errors:
//   - invalid items (struct/enum) inside trait/impl/extern blocks post-expansion
//   - tail-of-block macro expansion in expression context (empty, item, let, multi-stmt, trailing semi)
//   - macro in match guard expanding to `let` / `($e:expr)` called with `let ...`
//   - edition 2018 `($p:pat)` with top-level `|`
//   - `($e:expr)` called with `box ...`
//   - const generic arg macro expanding to nested braces `{ N }`
func (ck *checker) r3CheckMacroContextsAndItems(f *syntax.File) {
	// Collect user macro_rules! definitions across the file.
	userMacros := map[string]*syntax.MacroRulesItem{}
	ck.r3WalkExpanded(f, func(n any) bool {
		if mr, ok := n.(*syntax.MacroRulesItem); ok && ck.in.cfgAttrs(mr.Attrs) {
			userMacros[mr.Name] = mr
		}
		return true
	})

	// (a) Invalid items inside trait/impl/extern blocks (including from MacroItem expansions!).
	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.ImplItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				switch sub.(type) {
				case *syntax.StructItem:
					ck.errorf(sub.ItemPos(), "", "struct is not supported in `trait`s or `impl`s")
				case *syntax.EnumItem:
					ck.errorf(sub.ItemPos(), "", "enum is not supported in `trait`s or `impl`s")
				}
			}
		case *syntax.TraitItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				switch sub.(type) {
				case *syntax.StructItem:
					ck.errorf(sub.ItemPos(), "", "struct is not supported in `trait`s or `impl`s")
				case *syntax.EnumItem:
					ck.errorf(sub.ItemPos(), "", "enum is not supported in `trait`s or `impl`s")
				}
			}
		case *syntax.ExternBlockItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				switch sub.(type) {
				case *syntax.StructItem:
					ck.errorf(sub.ItemPos(), "", "struct is not supported in `extern` blocks")
				case *syntax.EnumItem:
					ck.errorf(sub.ItemPos(), "", "enum is not supported in `extern` blocks")
				}
			}
		}
		return true
	})

	// (b) Tail-of-block macro in expression position (`!ms.Semi && ms.Mac.Delim != '{'`).
	ck.r3WalkExpanded(f, func(n any) bool {
		b, ok := n.(*syntax.BlockExpr)
		if !ok || len(b.Stmts) == 0 {
			return true
		}
		last := b.Stmts[len(b.Stmts)-1]
		ms, ok := last.(*syntax.MacroStmt)
		if !ok || ms.Semi || ms.Mac == nil || ms.Mac.Delim == '{' {
			return true
		}
		if len(ms.Mac.Path.Segments) == 0 || ms.Mac.Path.Segments[0].Mark != 0 {
			return true
		}
		mname := r3LastSegName(ms.Mac.Path)
		if mname == "macro_rules" && userMacros["macro_rules"] == nil {
			ck.errorf(ms.Mac.Pos, "", "cannot find macro `macro_rules` in this scope")
			return true
		}
		if userMacros[mname] == nil {
			return true
		}
		ex, ok := ck.in.g.macroCache[ms.Mac].(stmtExpansion)
		if !ok {
			return true
		}
		if ex.expr == nil && len(ex.stmts) == 0 {
			ck.errorf(ms.Mac.Pos, "", "macro expansion ends with an incomplete expression")
		} else if len(ex.stmts) > 1 {
			ck.errorf(ms.Mac.Pos, "", "macro expansion ignores tokens following expression")
		} else if len(ex.stmts) == 1 {
			switch s0 := ex.stmts[0].(type) {
			case *syntax.ItemStmt:
				ck.errorf(ms.Mac.Pos, "", "expected expression, found item")
			case *syntax.LetStmt:
				ck.errorf(ms.Mac.Pos, "", "expected expression, found `let` statement")
			case *syntax.ExprStmt:
				if s0.Semi && ck.lintLevelDeny("semicolon_in_expressions_from_macros", true, ms.Attrs) {
					switch r3UnparenExpr(s0.Expr).(type) {
					case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
					default:
						ck.errorf(ms.Mac.Pos, "", "trailing semicolon in macro used in expression position")
					}
				}
			case *syntax.MacroStmt:
				if s0.Semi && ck.lintLevelDeny("semicolon_in_expressions_from_macros", true, ms.Attrs) {
					ck.errorf(ms.Mac.Pos, "", "trailing semicolon in macro used in expression position")
				}
			}
		}
		return true
	})

	// (c) Macro calls matching `$e:expr` with `let ...` or `box ...`, edition 2018 `$p:pat` with `|`,
	//     and match guard macros expanding to `let`.
	checkMacroCall := func(mac *syntax.MacroCall) {
		if mac == nil || mac.Path == nil || len(mac.Path.Segments) == 0 {
			return
		}
		mname := r3LastSegName(mac.Path)
		if mname == "macro_rules" {
			if userMacros["macro_rules"] == nil {
				ck.errorf(mac.Pos, "", "cannot find macro `macro_rules` in this scope")
			}
			return
		}
		mr := userMacros[mname]
		if mr == nil || len(mac.Tokens) == 0 {
			return
		}
		// Check first arm `$e:expr` with `box ...` or `let ...`
		if len(mr.Rules) >= 1 {
			m0 := mr.Rules[0].Matcher
			isSingleExpr := len(m0) == 4 && m0[0].Text == "$" && m0[2].Text == ":" && m0[3].Text == "expr"
			isSinglePat := len(m0) == 4 && m0[0].Text == "$" && m0[2].Text == ":" && m0[3].Text == "pat"
			if isSingleExpr {
				if mac.Tokens[0].Text == "box" {
					ck.errorf(mac.Tokens[0].Pos, "", "expected expression, found reserved keyword `box`")
				}
				if mac.Tokens[0].Text == "let" && !r3HasFeature(f, "let_chains") {
					// Check if no rule matches `let` literally
					matchesLitLet := false
					for _, r := range mr.Rules {
						if len(r.Matcher) > 0 && r.Matcher[0].Text == "let" {
							matchesLitLet = true
						}
					}
					if !matchesLitLet {
						ck.errorf(mac.Tokens[0].Pos, "", "no rules expected keyword `let`")
					}
				}
			}
			// Edition 2015/2018: `($p:pat)` rejects top-level `|` or-patterns!
			if isSinglePat && len(mr.Rules) == 1 && ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2021 {
				depth := 0
				for _, tok := range mac.Tokens {
					switch tok.Text {
					case "(", "[", "{":
						depth++
					case ")", "]", "}":
						if depth > 0 {
							depth--
						}
					case "|":
						if depth == 0 {
							ck.errorf(tok.Pos, "", "no rules expected `|`")
							return
						}
					}
				}
			}
		}
	}

	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.MacroItem:
			checkMacroCall(x.Mac)
		case *syntax.MacroStmt:
			checkMacroCall(x.Mac)
		case *syntax.MacroExpr:
			checkMacroCall(x.Mac)
		case *syntax.MatchExpr:
			for _, arm := range x.Arms {
				if me, ok := r3UnparenExpr(arm.Guard).(*syntax.MacroExpr); ok && me.Mac != nil {
					if ex, ok := ck.in.g.macroCache[me.Mac].(syntax.Expr); ok && ex != nil {
						if _, isLet := ex.(*syntax.LetExpr); isLet {
							ck.errorf(me.Pos, "", "expected expression, found `let` statement")
						} else if blk, ok := ex.(*syntax.BlockExpr); ok && len(blk.Stmts) > 0 {
							if _, isLet := blk.Stmts[0].(*syntax.LetStmt); isLet {
								ck.errorf(me.Pos, "", "expected expression, found `let` statement")
							}
						}
					} else if mr := userMacros[r3LastSegName(me.Mac.Path)]; mr != nil {
						for _, r := range mr.Rules {
							if len(r.Body) > 0 && r.Body[0].Text == "let" {
								ck.errorf(me.Pos, "", "expected expression, found `let` statement")
								break
							}
						}
					}
				}
			}
		}
		return true
	})

	// Check invoked macro_rules! bodies for invalid `$crate` item/rename positions
	// (since expandUser rewrites `$crate` to `crate` before parsing).
	invokedMacros := map[string]syntax.Pos{}
	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.MacroItem:
			if x.Mac != nil {
				invokedMacros[r3LastSegName(x.Mac.Path)] = x.Mac.Pos
			}
		case *syntax.MacroStmt:
			if x.Mac != nil {
				invokedMacros[r3LastSegName(x.Mac.Path)] = x.Mac.Pos
			}
		case *syntax.MacroExpr:
			if x.Mac != nil {
				invokedMacros[r3LastSegName(x.Mac.Path)] = x.Mac.Pos
			}
		}
		return true
	})
	for mname, pos := range invokedMacros {
		mr := userMacros[mname]
		if mr == nil {
			continue
		}
		for _, r := range mr.Rules {
			toks := r.Body
			for i := 0; i+1 < len(toks); i++ {
				isDollarCrate := func(idx int) (bool, int) {
					if idx < len(toks) && toks[idx].Text == "$crate" {
						return true, idx + 1
					}
					if idx+1 < len(toks) && toks[idx].Text == "$" && toks[idx+1].Text == "crate" {
						return true, idx + 2
					}
					return false, idx
				}
				// `struct $crate`, `enum $crate`, `trait $crate`, `fn $crate`
				if toks[i].Text == "struct" || toks[i].Text == "enum" || toks[i].Text == "trait" || toks[i].Text == "fn" {
					if ok, _ := isDollarCrate(i + 1); ok {
						ck.errorf(pos, "", "expected identifier, found reserved identifier `$crate`")
						break
					}
				}
				// `use ... as $crate;` (NOT a cast `x as $crate::Foo`!)
				if toks[i].Text == "as" {
					if ok, next := isDollarCrate(i + 1); ok && (next >= len(toks) || toks[next].Text == ";") {
						ck.errorf(pos, "", "expected identifier, found reserved identifier `$crate`")
						break
					}
				}
				// `use $crate;`
				if toks[i].Text == "use" {
					if ok, next := isDollarCrate(i + 1); ok && next < len(toks) && toks[next].Text == ";" {
						ck.errorf(pos, "", "imports need to be explicitly named")
						break
					}
				}
			}
		}
	}

	// (d) Const generic arg `{ mac!() }` where `mac!()` expands to nested `{ N }` referencing a const generic param!
	ck.r3WalkExpanded(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) {
			return true
		}
		constParams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.ConstParam {
				constParams[gp.Name] = true
			}
		}
		if len(constParams) == 0 {
			return true
		}
		checkConstArg := func(c syntax.Expr) {
			blk, ok := c.(*syntax.BlockExpr)
			if !ok || len(blk.Stmts) != 1 {
				return
			}
			var inner syntax.Expr
			var innerMac *syntax.MacroCall
			if es, ok := blk.Stmts[0].(*syntax.ExprStmt); ok {
				inner = es.Expr
			} else if ms, ok := blk.Stmts[0].(*syntax.MacroStmt); ok && ms.Mac != nil {
				innerMac = ms.Mac
				if ex, ok := ck.in.g.macroCache[ms.Mac].(stmtExpansion); ok {
					if ex.expr != nil {
						inner = ex.expr
					} else if len(ex.stmts) == 1 {
						if es, ok := ex.stmts[0].(*syntax.ExprStmt); ok {
							inner = es.Expr
						}
					}
				}
			}
			if me, ok := inner.(*syntax.MacroExpr); ok && me.Mac != nil {
				innerMac = me.Mac
				if ex, ok := ck.in.g.macroCache[me.Mac].(syntax.Expr); ok {
					inner = ex
				}
			}
			if innerMac == nil {
				return
			}
			if innerBlk, ok := inner.(*syntax.BlockExpr); ok {
				refsConstParam := false
				visitSyntax(innerBlk, func(bn any) bool {
					if pe, ok := bn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && constParams[pe.Path.Segments[0].Name] {
						refsConstParam = true
					}
					return true
				})
				if refsConstParam {
					ck.errorf(innerBlk.Pos, "", "generic parameters may not be used in const operations")
				}
			} else if innerMac != nil {
				if mr := userMacros[r3LastSegName(innerMac.Path)]; mr != nil {
					for _, r := range mr.Rules {
						if len(r.Body) >= 3 && r.Body[0].Text == "{" && r.Body[len(r.Body)-1].Text == "}" {
							for _, tok := range r.Body[1 : len(r.Body)-1] {
								if tok.Kind == syntax.Ident && constParams[tok.Text] {
									ck.errorf(innerMac.Pos, "", "generic parameters may not be used in const operations")
									break
								}
							}
						}
					}
				}
			}
		}
		visitSyntax(fn, func(sn any) bool {
			if pt, ok := sn.(*syntax.PathType); ok && pt.Path != nil {
				for _, seg := range pt.Path.Segments {
					if seg.Args != nil {
						for _, ga := range seg.Args.Args {
							if ga.Const != nil {
								checkConstArg(ga.Const)
							}
						}
					}
				}
			}
			return true
		})
		return true
	})
}

// 16. Remaining noncode lints (strictly guarded by ck.lintDenied / ck.lintLevelDeny):
//   - break_with_label_and_loop
//   - static_mut_refs (edition >= 2024, macro-declared static mut)
//   - unused_parens on function arguments
//   - per-struct dead_code fields (derive Clone/Debug, offset_of!) & unreachable impl of #[allow(dead_code)] struct
//   - nested #[deprecated] inside #[deprecated] mod
//   - unused_imports (std::io::BufRead & #[test]-only module imports)
//   - mismatched_lifetime_syntaxes with macro-expanded return type
func (ck *checker) r3CheckNoncodeLintsExtra(f *syntax.File, idx *ncCrateIndex) {
	// (a) `#![deny(break_with_label_and_loop)]` (including macro-expanded break `'l { ... }`,
	//     but NOT `unsafe { ... }` / `async { ... }` / `const { ... }` / `try { ... }`)
	if ck.lintDenied("break_with_label_and_loop") {
		ck.r3WalkExpanded(f, func(n any) bool {
			if br, ok := n.(*syntax.BreakExpr); ok && br.Label != "" && br.X != nil {
				switch bx := br.X.(type) {
				case *syntax.BlockExpr:
					if !bx.Unsafe && !bx.Async && !bx.Const && !bx.Try {
						ck.errorf(br.Pos, "", "this labeled break expression is easy to confuse with an unlabeled break with a labeled value expression")
					}
				case *syntax.LoopExpr, *syntax.WhileExpr, *syntax.ForExpr:
					ck.errorf(br.Pos, "", "this labeled break expression is easy to confuse with an unlabeled break with a labeled value expression")
				}
			}
			return true
		})
	}

	// (b) Edition 2024 `static_mut_refs` for macro-declared `static mut`
	mutStatics := map[string]bool{}
	ck.r3WalkExpanded(f, func(n any) bool {
		if st, ok := n.(*syntax.StaticItem); ok && st.Mut && ck.in.cfgAttrs(st.Attrs) {
			mutStatics[st.Name] = true
		}
		return true
	})
	if len(mutStatics) > 0 {
		ed2024 := ck.in.g.edition >= syntax.Edition2024
		ck.r3WalkExpanded(f, func(n any) bool {
			fn, ok := n.(*syntax.FnItem)
			if !ok || fn.Body == nil || !ck.in.cfgAttrs(fn.Attrs) {
				return true
			}
			if !ck.lintLevelDeny("static_mut_refs", ed2024, fn.Attrs) {
				return true
			}
			visitSyntax(fn.Body, func(bn any) bool {
				switch x := bn.(type) {
				case *syntax.MethodCallExpr:
					if pe, ok := r3UnparenExpr(x.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && mutStatics[pe.Path.Segments[0].Name] {
						ck.errorf(pe.Pos, "", "creating a shared reference to mutable static")
					}
				case *syntax.RefExpr:
					if !x.Raw {
						if pe, ok := r3UnparenExpr(x.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && mutStatics[pe.Path.Segments[0].Name] {
							ck.errorf(x.Pos, "", "creating a shared reference to mutable static")
						}
					}
				}
				return true
			})
			return true
		})
	}

	// (c) `#![deny(unused_parens)]` around function argument (e.g. `unary((routine()))`)
	if ck.lintDenied("unused_parens") {
		ck.r3WalkExpanded(f, func(n any) bool {
			fn, ok := n.(*syntax.FnItem)
			if !ok || fn.Body == nil || !ck.in.cfgAttrs(fn.Attrs) || !ck.lintDenied("unused_parens", fn.Attrs) {
				return true
			}
			ck.r3WalkExpanded(fn.Body, func(bn any) bool {
				ce, ok := bn.(*syntax.CallExpr)
				if !ok {
					return true
				}
				for _, arg := range ce.Args {
					if pe, ok := arg.(*syntax.ParenExpr); ok && pe.X != nil {
						// Skip if inner is closure/range/assign/cast where parens may be meaningful.
						switch pe.X.(type) {
						case *syntax.ClosureExpr, *syntax.RangeExpr, *syntax.AssignExpr, *syntax.CastExpr:
							continue
						}
						ck.errorf(pe.Pos, "", "unnecessary parentheses around function argument")
					}
				}
				return true
			})
			return true
		})
	}

	// (d) Per-struct `dead_code` field analysis & unreachable impl of `#[allow(dead_code)]` struct
	if ck.lintDenied("dead_code") && !ck.isLibCrate(f) {
		ck.r3CheckDeadCodeExtra(f, idx)
	}

	// (e) `#![deny(deprecated)]` nested inside `#[deprecated] mod` when inner items ALSO have `#[deprecated]`
	//     Note: `#![allow(warnings)]` does NOT downgrade an explicit `#![deny(deprecated)]`!
	if ck.r3LintExplicitlyDenied("deprecated") {
		ck.r3WalkExpanded(f, func(n any) bool {
			mod, ok := n.(*syntax.ModItem)
			if !ok || !mod.Inline || !ncHasAttr(mod.Attrs, "deprecated") || !ck.r3LintExplicitlyDenied("deprecated", mod.Attrs, mod.InnerAttrs) {
				return true
			}
			depItems := map[string]bool{}
			for _, sub := range ck.r3ExpandedItems(mod.Items) {
				if !ncHasAttr(itemAttrs(sub), "deprecated") {
					continue
				}
				switch s := sub.(type) {
				case *syntax.FnItem:
					depItems[s.Name] = true
				case *syntax.StructItem:
					depItems[s.Name] = true
				case *syntax.EnumItem:
					depItems[s.Name] = true
				case *syntax.TraitItem:
					depItems[s.Name] = true
				case *syntax.TypeAliasItem:
					depItems[s.Name] = true
				case *syntax.ConstItem:
					depItems[s.Name] = true
				case *syntax.StaticItem:
					depItems[s.Name] = true
				}
			}
			if len(depItems) == 0 {
				return true
			}
			for _, sub := range ck.r3ExpandedItems(mod.Items) {
				if ncHasAttr(itemAttrs(sub), "deprecated") || !ck.r3LintExplicitlyDenied("deprecated", mod.Attrs, mod.InnerAttrs, itemAttrs(sub)) {
					continue
				}
				visitSyntax(sub, func(sn any) bool {
					switch x := sn.(type) {
					case *syntax.PathType:
						if x.Path != nil && len(x.Path.Segments) == 1 && depItems[x.Path.Segments[0].Name] {
							ck.errorf(x.Path.Pos, "", "use of deprecated item `%s`", x.Path.Segments[0].Name)
						}
					case *syntax.PathExpr:
						if x.Path != nil && len(x.Path.Segments) == 1 && depItems[x.Path.Segments[0].Name] {
							ck.errorf(x.Path.Pos, "", "use of deprecated item `%s`", x.Path.Segments[0].Name)
						}
					case *syntax.Bound:
						if x.Trait != nil && len(x.Trait.Segments) == 1 && depItems[x.Trait.Segments[0].Name] {
							ck.errorf(x.Trait.Pos, "", "use of deprecated trait `%s`", x.Trait.Segments[0].Name)
						}
					case *syntax.ImplItem:
						if x.Trait != nil && len(x.Trait.Segments) == 1 && depItems[x.Trait.Segments[0].Name] {
							ck.errorf(x.Trait.Pos, "", "use of deprecated trait `%s`", x.Trait.Segments[0].Name)
						}
					}
					return true
				})
			}
			return true
		})
	}

	// (f) `#![deny(unused_imports)]` (BufRead & #[test]-only module imports)
	if ck.lintDenied("unused_imports") {
		ck.r3CheckUnusedImportsExtra(f)
	}

	// (g) `#![deny(mismatched_lifetime_syntaxes)]` with macro-expanded return type
	if ck.lintDenied("mismatched_lifetime_syntaxes") {
		ltStructs := map[string]bool{}
		ck.r3WalkExpanded(f, func(n any) bool {
			if st, ok := n.(*syntax.StructItem); ok {
				for _, gp := range st.Generics.Params {
					if gp.Kind == syntax.LifetimeParam {
						ltStructs[st.Name] = true
						break
					}
				}
			}
			return true
		})
		ck.r3WalkExpanded(f, func(n any) bool {
			fn, ok := n.(*syntax.FnItem)
			if !ok || fn.Sig.Ret == nil || !ck.lintDenied("mismatched_lifetime_syntaxes", fn.Attrs) {
				return true
			}
			mt, ok := fn.Sig.Ret.(*syntax.MacroType)
			if !ok || mt.Mac == nil {
				return true
			}
			// Check if fn has named input lifetime
			hasNamedInputLt := false
			for _, p := range fn.Sig.Params {
				visitSyntax(p.Type, func(tn any) bool {
					if rt, ok := tn.(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'_" && rt.Lifetime != "'static" {
						hasNamedInputLt = true
					}
					return true
				})
			}
			if !hasNamedInputLt {
				return true
			}
			expTy, ok := ck.in.g.macroCache[mt.Mac].(syntax.Type)
			if !ok || expTy == nil {
				return true
			}
			hasHiddenOrElided := false
			visitSyntax(expTy, func(tn any) bool {
				switch t := tn.(type) {
				case *syntax.RefType:
					if t.Lifetime == "" || t.Lifetime == "'_" {
						hasHiddenOrElided = true
					}
				case *syntax.PathType:
					if t.Path != nil && len(t.Path.Segments) > 0 {
						last := t.Path.Segments[len(t.Path.Segments)-1]
						if ltStructs[last.Name] && (last.Args == nil || len(last.Args.Args) == 0) {
							hasHiddenOrElided = true
						}
					}
				}
				return true
			})
			if hasHiddenOrElided {
				ck.errorf(mt.Mac.Pos, "", "hiding or eliding a lifetime that's named elsewhere is confusing")
			}
			return true
		})
	}
}

func (ck *checker) isLibCrate(f *syntax.File) bool {
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "crate_type" {
			for _, tok := range a.Tokens {
				if tok.Kind == syntax.Str && tok.Val != "bin" {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) r3CheckDeadCodeExtra(f *syntax.File, idx *ncCrateIndex) {
	// Per-struct field reads (for structs with #[derive(Clone/Debug)], custom impl Clone, or offset_of!).
	hasOffsetOf := false
	structMap := map[string]*syntax.StructItem{}
	for _, it := range ck.r3ExpandedItems(f.Items) {
		if st, ok := it.(*syntax.StructItem); ok && !st.Vis.Pub && st.Kind == syntax.NamedFields {
			structMap[st.Name] = st
		}
	}
	// Resolve trait assoc type `impl Trait for () { type Assoc = Delta; }` for offset_of! projection.
	assocTarget := map[string]string{}
	for _, it := range ck.r3ExpandedItems(f.Items) {
		if im, ok := it.(*syntax.ImplItem); ok && im.Trait != nil {
			tr := r3LastSegName(im.Trait)
			for _, sub := range ck.r3ExpandedItems(im.Items) {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ta.Type != nil {
					if pt, ok := r3StripParensType(ta.Type).(*syntax.PathType); ok {
						assocTarget[tr+"::"+ta.Name] = r3LastSegName(pt.Path)
					}
				}
			}
		}
	}
	fieldTypeStruct := func(st *syntax.StructItem, fname string) string {
		if st == nil {
			return ""
		}
		for _, fld := range st.Fields {
			if fld.Name == fname {
				if pt, ok := r3StripParensType(fld.Type).(*syntax.PathType); ok {
					if pt.Path != nil && pt.Path.QTrait != nil && len(pt.Path.Segments) > 0 {
						key := r3LastSegName(pt.Path.QTrait) + "::" + pt.Path.Segments[len(pt.Path.Segments)-1].Name
						if target := assocTarget[key]; target != "" {
							return target
						}
					}
					return r3LastSegName(pt.Path)
				}
			}
		}
		return ""
	}

	readByStruct := map[string]map[string]bool{}
	markRead := func(sname, fname string) {
		if sname == "" || fname == "" {
			return
		}
		if readByStruct[sname] == nil {
			readByStruct[sname] = map[string]bool{}
		}
		readByStruct[sname][fname] = true
	}
	// Track structs referenced/constructed in live code (outside impls of themselves).
	usedStruct := map[string]bool{}
	// Also track wildcard field reads (if we can't determine receiver struct, mark conservatively).
	anyStructFieldRead := map[string]bool{}

	for _, it := range ck.r3ExpandedItems(f.Items) {
		switch x := it.(type) {
		case *syntax.ImplItem:
			selfName := ""
			if pt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok {
				selfName = r3LastSegName(pt.Path)
			}
			visitSyntax(x, func(n any) bool {
				switch node := n.(type) {
				case *syntax.FieldExpr:
					if pe, ok := r3UnparenExpr(node.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self" {
						markRead(selfName, node.Name)
					} else {
						anyStructFieldRead[node.Name] = true
					}
				case *syntax.StructPat:
					sname := r3LastSegName(node.Path)
					if sname == "Self" {
						sname = selfName
					}
					for _, fp := range node.Fields {
						markRead(sname, fp.Name)
					}
				}
				return true
			})
		case *syntax.FnItem:
			if hasAttr(x.Attrs, "test") {
				continue
			}
			visitSyntax(x, func(n any) bool {
				switch node := n.(type) {
				case *syntax.StructExpr:
					usedStruct[r3LastSegName(node.Path)] = true
				case *syntax.PathExpr:
					if node.Path != nil && len(node.Path.Segments) == 1 && structMap[node.Path.Segments[0].Name] != nil {
						usedStruct[node.Path.Segments[0].Name] = true
					}
				case *syntax.FieldExpr:
					anyStructFieldRead[node.Name] = true
				case *syntax.StructPat:
					sname := r3LastSegName(node.Path)
					for _, fp := range node.Fields {
						markRead(sname, fp.Name)
					}
				case *syntax.MacroExpr:
					if node.Mac != nil && r3LastSegName(node.Mac.Path) == "offset_of" {
						hasOffsetOf = true
						// Parse `offset_of!(Type, f1.f2)`
						toks := node.Mac.Tokens
						comma := -1
						depth := 0
						for i, t := range toks {
							switch t.Text {
							case "(", "[", "{", "<":
								depth++
							case ")", "]", "}", ">":
								if depth > 0 {
									depth--
								}
							case ",":
								if depth == 0 && comma < 0 {
									comma = i
								}
							}
						}
						if comma > 0 {
							// Find first struct name in type part
							curStruct := ""
							for _, t := range toks[:comma] {
								if t.Kind == syntax.Ident && structMap[t.Text] != nil {
									curStruct = t.Text
									usedStruct[curStruct] = true
									break
								}
							}
							if curStruct != "" {
								for _, t := range toks[comma+1:] {
									if t.Kind == syntax.Ident {
										markRead(curStruct, t.Text)
										curStruct = fieldTypeStruct(structMap[curStruct], t.Text)
									}
								}
							}
						}
					}
				case *syntax.MacroStmt:
					if node.Mac != nil && r3LastSegName(node.Mac.Path) == "offset_of" {
						hasOffsetOf = true
						toks := node.Mac.Tokens
						comma := -1
						depth := 0
						for i, t := range toks {
							switch t.Text {
							case "(", "[", "{", "<":
								depth++
							case ")", "]", "}", ">":
								if depth > 0 {
									depth--
								}
							case ",":
								if depth == 0 && comma < 0 {
									comma = i
								}
							}
						}
						if comma > 0 {
							curStruct := ""
							for _, t := range toks[:comma] {
								if t.Kind == syntax.Ident && structMap[t.Text] != nil {
									curStruct = t.Text
									usedStruct[curStruct] = true
									break
								}
							}
							if curStruct != "" {
								for _, t := range toks[comma+1:] {
									if t.Kind == syntax.Ident {
										markRead(curStruct, t.Text)
										curStruct = fieldTypeStruct(structMap[curStruct], t.Text)
									}
								}
							}
						}
					}
				}
				return true
			})
		}
	}

	if hasOffsetOf || len(structMap) > 0 {
		for sname, st := range structMap {
			if !usedStruct[sname] || !ck.lintDenied("dead_code", st.Attrs) {
				continue
			}
			// Only apply when `offset_of!` is used OR struct has `#[derive(Clone)]`/`#[derive(Debug)]`
			// OR struct has no reads outside impl Clone (precise trigger for unread fields).
			if !hasOffsetOf {
				hasCloneDebug := false
				for _, a := range st.Attrs {
					if a.Path == "derive" {
						for _, tok := range a.Tokens {
							if tok.Text == "Clone" || tok.Text == "Debug" {
								hasCloneDebug = true
							}
						}
					}
				}
				if !hasCloneDebug {
					continue
				}
			}
			for _, fld := range st.Fields {
				if fld.Vis.Pub || strings.HasPrefix(fld.Name, "_") || !ck.lintDenied("dead_code", st.Attrs, fld.Attrs) {
					continue
				}
				if !readByStruct[sname][fld.Name] && !anyStructFieldRead[fld.Name] {
					ck.errorf(fld.Pos, "", "field `%s` is never read", fld.Name)
					break
				}
			}
		}
	}

	// Unreachable trait impl for a private `#[allow(dead_code)]` struct calling private `fn bar()`!
	deadAllowStructs := map[string]bool{}
	for _, it := range ck.r3ExpandedItems(f.Items) {
		if st, ok := it.(*syntax.StructItem); ok && !st.Vis.Pub && ck.lintAllowed("dead_code", st.Attrs) && !usedStruct[st.Name] {
			deadAllowStructs[st.Name] = true
		}
	}
	if len(deadAllowStructs) > 0 {
		calledInLive := map[string]bool{}
		calledInDeadImpl := map[string]bool{}
		for _, it := range ck.r3ExpandedItems(f.Items) {
			if im, ok := it.(*syntax.ImplItem); ok {
				selfName := ""
				if pt, ok := r3StripParensType(im.SelfTy).(*syntax.PathType); ok {
					selfName = r3LastSegName(pt.Path)
				}
				target := calledInLive
				if deadAllowStructs[selfName] {
					target = calledInDeadImpl
				}
				visitSyntax(im, func(n any) bool {
					if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
						target[pe.Path.Segments[0].Name] = true
					}
					return true
				})
				continue
			}
			visitSyntax(it, func(n any) bool {
				if pe, ok := n.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					calledInLive[pe.Path.Segments[0].Name] = true
				}
				return true
			})
		}
		for _, it := range ck.r3ExpandedItems(f.Items) {
			if fn, ok := it.(*syntax.FnItem); ok && !fn.Vis.Pub && fn.Name != "main" && !strings.HasPrefix(fn.Name, "_") && ck.lintDenied("dead_code", fn.Attrs) {
				if calledInDeadImpl[fn.Name] && !calledInLive[fn.Name] {
					ck.errorf(fn.Pos, "", "function `%s` is never used", fn.Name)
				}
			}
		}
	}
}

func (ck *checker) r3CheckUnusedImportsExtra(f *syntax.File) {
	// Collect local non-trait definitions at crate root so `use super::a;` is known non-trait.
	rootNonTraits := map[string]bool{}
	for _, it := range ck.r3ExpandedItems(f.Items) {
		switch x := it.(type) {
		case *syntax.FnItem:
			rootNonTraits[x.Name] = true
		case *syntax.ConstItem:
			rootNonTraits[x.Name] = true
		case *syntax.StaticItem:
			rootNonTraits[x.Name] = true
		}
	}

	var checkMod func(items []syntax.Item, modAttrs []syntax.Attr, isRoot bool)
	checkMod = func(items []syntax.Item, modAttrs []syntax.Attr, isRoot bool) {
		if !ck.lintDenied("unused_imports", modAttrs) {
			return
		}
		usedIdents := map[string]bool{}
		usedBufReadMethods := false
		for _, it := range ck.r3ExpandedItems(items) {
			if _, isUse := it.(*syntax.UseItem); isUse {
				continue
			}
			if fn, ok := it.(*syntax.FnItem); ok && hasAttr(fn.Attrs, "test") {
				// `#[test]` functions are elided when not running tests!
				continue
			}
			if mod, ok := it.(*syntax.ModItem); ok {
				if mod.Inline {
					checkMod(mod.Items, append(append([]syntax.Attr{}, modAttrs...), append(mod.Attrs, mod.InnerAttrs...)...), false)
				}
				continue
			}
			visitSyntax(it, func(n any) bool {
				switch x := n.(type) {
				case *syntax.PathExpr:
					if x.Path != nil {
						for _, seg := range x.Path.Segments {
							usedIdents[seg.Name] = true
						}
					}
				case *syntax.PathType:
					if x.Path != nil {
						for _, seg := range x.Path.Segments {
							usedIdents[seg.Name] = true
						}
					}
				case *syntax.MethodCallExpr:
					switch x.Method {
					case "read_line", "read_until", "fill_buf", "consume", "has_data_left", "skip_until", "split":
						usedBufReadMethods = true
					case "lines":
						// `str::lines()` does NOT use `BufRead::lines()`!
						// Only count `.lines()` if receiver is NOT a `&str`/`String` param.
						isStr := false
						if pe, ok := r3UnparenExpr(x.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
							if fn, ok := it.(*syntax.FnItem); ok {
								for _, p := range fn.Sig.Params {
									if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name == pe.Path.Segments[0].Name {
										if rt, ok := r3StripParensType(p.Type).(*syntax.RefType); ok {
											if pt, ok := r3StripParensType(rt.Elem).(*syntax.PathType); ok && r3LastSegName(pt.Path) == "str" {
												isStr = true
											}
										}
									}
								}
							}
						}
						if !isStr {
							usedBufReadMethods = true
						}
					}
				}
				return true
			})
		}

		for _, it := range ck.r3ExpandedItems(items) {
			ui, ok := it.(*syntax.UseItem)
			if !ok || ui.Vis.Pub || !ck.lintDenied("unused_imports", modAttrs, ui.Attrs) {
				continue
			}
			var checkTree func(prefix []string, t *syntax.UseTree)
			checkTree = func(prefix []string, t *syntax.UseTree) {
				if t == nil || t.Glob {
					return
				}
				full := append(append([]string{}, prefix...), t.Path...)
				if len(t.Children) > 0 {
					for _, ch := range t.Children {
						checkTree(full, ch)
					}
					return
				}
				if len(full) == 0 {
					return
				}
				local := full[len(full)-1]
				if t.Rename != "" {
					local = t.Rename
				}
				if local == "_" || local == "self" || usedIdents[local] {
					return
				}
				joined := strings.Join(full, "::")
				if (joined == "std::io::BufRead" || joined == "io::BufRead") && !usedBufReadMethods {
					ck.errorf(t.Pos, "", "unused import: `%s`", joined)
				} else if !isRoot && len(full) == 2 && full[0] == "super" && rootNonTraits[full[1]] {
					ck.errorf(t.Pos, "", "unused import: `%s`", joined)
				}
			}
			checkTree(nil, ui.Tree)
		}
	}
	checkMod(f.Items, nil, true)
}

// 17. Private inferred type (privacy__private-inferred-type-1.rs):
// If a trait's ONLY impl in the crate has a SelfTy referencing a private type from another module,
// calling a method of that trait from outside that module infers the private type.
func (ck *checker) r3CheckPrivateInferredType(f *syntax.File) {
	privTypes := map[string]string{}    // "mod::Type" -> mod
	typeMod := map[string]string{}      // "Type" -> mod (when unique in file)
	traitMethods := map[string]string{} // methodName -> traitName (when unique)
	traitImpls := map[string][]*syntax.ImplItem{}
	implMod := map[*syntax.ImplItem]string{}

	var collect func(items []syntax.Item, curMod string)
	collect = func(items []syntax.Item, curMod string) {
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.StructItem:
				if !x.Vis.Pub && curMod != "" {
					privTypes[curMod+"::"+x.Name] = curMod
					typeMod[x.Name] = curMod
				}
			case *syntax.EnumItem:
				if !x.Vis.Pub && curMod != "" {
					privTypes[curMod+"::"+x.Name] = curMod
					typeMod[x.Name] = curMod
				}
			case *syntax.TraitItem:
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					if fn, ok := sub.(*syntax.FnItem); ok {
						traitMethods[fn.Name] = x.Name
					}
				}
			case *syntax.ImplItem:
				if x.Trait != nil {
					tr := r3LastSegName(x.Trait)
					traitImpls[tr] = append(traitImpls[tr], x)
					implMod[x] = curMod
				}
			case *syntax.ModItem:
				if x.Inline {
					next := x.Name
					if curMod != "" {
						next = curMod + "::" + x.Name
					}
					collect(x.Items, next)
				}
			}
		}
	}
	collect(f.Items, "")

	// Identify traits whose sole impl uses a private type of a submodule.
	solePrivTrait := map[string]struct{ tyName, mod string }{}
	for tr, ims := range traitImpls {
		if len(ims) != 1 {
			continue
		}
		im := ims[0]
		m := implMod[im]
		if m == "" {
			continue
		}
		foundPriv := ""
		visitSyntax(im.SelfTy, func(tn any) bool {
			if pt, ok := tn.(*syntax.PathType); ok {
				name := r3LastSegName(pt.Path)
				if privTypes[m+"::"+name] == m {
					foundPriv = name
				}
			}
			return true
		})
		if foundPriv != "" {
			solePrivTrait[tr] = struct{ tyName, mod string }{foundPriv, m}
		}
	}
	if len(solePrivTrait) == 0 {
		return
	}

	var checkMod func(items []syntax.Item, curMod string)
	checkMod = func(items []syntax.Item, curMod string) {
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					next := x.Name
					if curMod != "" {
						next = curMod + "::" + x.Name
					}
					checkMod(x.Items, next)
				}
			case *syntax.FnItem:
				if x.Body == nil {
					continue
				}
				visitSyntax(x.Body, func(n any) bool {
					switch call := n.(type) {
					case *syntax.MethodCallExpr:
						if tr := traitMethods[call.Method]; tr != "" {
							if info, ok := solePrivTrait[tr]; ok && curMod != info.mod && !strings.HasPrefix(curMod, info.mod+"::") {
								ck.errorf(call.Pos, "", "type `%s` is private", info.tyName)
							}
						}
					case *syntax.CallExpr:
						if pe, ok := r3UnparenExpr(call.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 2 {
							tr := pe.Path.Segments[len(pe.Path.Segments)-2].Name
							if info, ok := solePrivTrait[tr]; ok && curMod != info.mod && !strings.HasPrefix(curMod, info.mod+"::") {
								ck.errorf(call.Pos, "", "type `%s` is private", info.tyName)
							}
						}
					}
					return true
				})
			}
		}
	}
	checkMod(f.Items, "")
}

func (ck *checker) r3LintExplicitlyDenied(lint string, extra ...[]syntax.Attr) bool {
	denied, forbidden := false, false
	apply := func(attrs []syntax.Attr) {
		for _, a := range attrs {
			level := a.Path
			switch level {
			case "deny", "forbid", "allow", "warn", "expect":
			default:
				continue
			}
			for _, n := range lintNames(a) {
				if n == "warnings" {
					// In rustc, `allow(warnings)` only silences warn-level lints, never `deny`!
					continue
				}
				if n != lint && !lintGroupContains(n, lint) {
					continue
				}
				switch {
				case level == "forbid":
					denied, forbidden = true, true
				case forbidden:
				case level == "deny":
					denied = true
				default:
					denied = false
				}
			}
		}
	}
	apply(ck.crateAttrs)
	for _, attrs := range ck.lintAttrs {
		apply(attrs)
	}
	for _, attrs := range extra {
		apply(attrs)
	}
	return denied
}

// ---------------------------------------------------------------------------
// Phase 2B: E0597, E0521, and noncode lifetime / HRTB / type-outlives rules
// ---------------------------------------------------------------------------

// Helper: build lifetime outlives relation `'a: 'b` declared in a fn/impl/trait generics + implied bounds from `&'a &'b T`.
type r3LtEnv struct {
	outlives map[string]map[string]bool // a -> set of b where a: b
	named    map[string]bool
	tyStatic map[string]bool // T: 'static
}

func newR3LtEnv(gs ...*syntax.Generics) *r3LtEnv {
	env := &r3LtEnv{
		outlives: map[string]map[string]bool{},
		named:    map[string]bool{},
		tyStatic: map[string]bool{},
	}
	add := func(a, b string) {
		if a == "" || b == "" {
			return
		}
		if env.outlives[a] == nil {
			env.outlives[a] = map[string]bool{}
		}
		env.outlives[a][b] = true
	}
	for _, g := range gs {
		if g == nil {
			continue
		}
		for _, gp := range g.Params {
			if gp.Kind == syntax.LifetimeParam {
				env.named[gp.Name] = true
				for _, b := range gp.Bounds {
					if b.Lifetime != "" {
						add(gp.Name, b.Lifetime)
					}
				}
			} else if gp.Kind == syntax.TypeParam {
				for _, b := range gp.Bounds {
					if b.Lifetime == "'static" {
						env.tyStatic[gp.Name] = true
					}
				}
			}
		}
		for _, wp := range g.Where {
			if wp.Lifetime != "" {
				env.named[wp.Lifetime] = true
				for _, b := range wp.Bounds {
					if b.Lifetime != "" {
						add(wp.Lifetime, b.Lifetime)
					}
				}
			}
			if wp.Type != nil {
				if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
					for _, b := range wp.Bounds {
						if b.Lifetime == "'static" {
							env.tyStatic[pt.Path.Segments[0].Name] = true
						}
					}
				}
			}
		}
	}
	return env
}

func (e *r3LtEnv) addImpliedFromType(t syntax.Type) {
	if t == nil {
		return
	}
	visitSyntax(t, func(n any) bool {
		if rt, ok := n.(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'_" {
			if inner, ok := r3StripParensType(rt.Elem).(*syntax.RefType); ok && inner.Lifetime != "" && inner.Lifetime != "'_" {
				// `&'a &'b T` implies `'b: 'a`!
				if e.outlives[inner.Lifetime] == nil {
					e.outlives[inner.Lifetime] = map[string]bool{}
				}
				e.outlives[inner.Lifetime][rt.Lifetime] = true
			}
		}
		return true
	})
}

func (e *r3LtEnv) proves(a, b string) bool {
	if a == b || a == "'static" || b == "" || b == "'_" {
		return true
	}
	if a == "" || a == "'_" {
		return false
	}
	vis := map[string]bool{a: true}
	q := []string{a}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for nxt := range e.outlives[cur] {
			if nxt == b || nxt == "'static" {
				return true
			}
			if !vis[nxt] {
				vis[nxt] = true
				q = append(q, nxt)
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 18. E0597: dropck cycles, user annotations, tail-of-block borrow, invariance, etc.

func (ck *checker) r3CheckDropckAndLifetimeE0597(f *syntax.File, idx *ncCrateIndex) {
	// Collect structs with custom Drop (directly or transitively through fields)
	directDrop := map[string]bool{}
	ck.r3WalkExpanded(f, func(n any) bool {
		im, ok := n.(*syntax.ImplItem)
		if !ok || im.Trait == nil || !ck.in.cfgAttrs(im.Attrs) {
			return true
		}
		if r3LastSegName(im.Trait) == "Drop" {
			if pt, ok := r3StripParensType(im.SelfTy).(*syntax.PathType); ok {
				directDrop[r3LastSegName(pt.Path)] = true
			}
		}
		return true
	})

	var typeHasCustomDrop func(t syntax.Type, depth int) bool
	typeHasCustomDrop = func(t syntax.Type, depth int) bool {
		if t == nil || depth > 8 {
			return false
		}
		t = r3StripParensType(t)
		switch x := t.(type) {
		case *syntax.DynTraitType:
			return true
		case *syntax.ArrayType:
			return typeHasCustomDrop(x.Elem, depth+1)
		case *syntax.SliceType:
			return typeHasCustomDrop(x.Elem, depth+1)
		case *syntax.TupleType:
			for _, el := range x.Elems {
				if typeHasCustomDrop(el, depth+1) {
					return true
				}
			}
		case *syntax.PathType:
			if x.Path == nil || len(x.Path.Segments) == 0 {
				return false
			}
			last := x.Path.Segments[len(x.Path.Segments)-1]
			name := last.Name
			if directDrop[name] {
				return true
			}
			if st := idx.structs[name]; st != nil {
				for _, fld := range st.Fields {
					if typeHasCustomDrop(fld.Type, depth+1) {
						return true
					}
				}
			}
			if last.Args != nil {
				for _, ga := range last.Args.Args {
					if ga.Type != nil && typeHasCustomDrop(ga.Type, depth+1) {
						return true
					}
				}
			}
		}
		return false
	}

	// Collect functions with `&'d dyn Trait<'d>` param (same lifetime on ref and dyn Trait!)
	fnSelfRefDynParam := map[string]bool{}
	// Collect `fn combine<T>(_: T, _: T)` (2 params sharing the same type param T)
	fnSameTyPair := map[string]bool{}
	// Collect `fn outlives<'a>(_: impl Sized + 'a)` or method `outlives<'a>(&'a self, _: impl Sized + 'a)`
	fnRequiresNamedLt := map[string]bool{}
	// Collect `trait X<'a> { type Y: Into<&'static str> ... }`
	traitAssocIntoStatic := map[string]bool{}
	// Collect `trait Fun { type F<'a> ...; fn identity<'a>(t: &'a Self::F<'a>) ... }`
	traitGatRefFn := map[string]string{} // methodName -> traitName
	// Collect `impl AddAssign for T<'l>` (invariant lifetime on AddAssign)
	addAssignLtTypes := map[string]bool{}
	// Collect `impl<'b> Bar<'b> for Foo<'b> { fn xmute<'a>(&'a self, u: &'b u32) -> &'a u32 }`
	methodCapturesParamToSelfLt := map[string]bool{}
	// Pre-index small maps once per file (avoids O(N^2) walks inside fn bodies!)
	methodReturnsDrop := map[string]bool{}
	fnNeedsSend := map[string]bool{}
	fnReturnsLtImplFuture := map[string]bool{}
	hasPairAssignImpl := false
	methodElidedRetStruct := map[string]string{} // methodName -> TargetStruct when returning `&'a TargetStruct<...>` with omitted lifetime arg

	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.FnItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			// Pre-index Send-requiring fns
			for _, gp := range x.Sig.Generics.Params {
				for _, b := range gp.Bounds {
					if r3LastSegName(b.Trait) == "Send" {
						fnNeedsSend[x.Name] = true
					}
				}
			}
			// Pre-index `fn async_load<'a, ...>(...) -> impl Future`
			if x.Sig.Ret != nil {
				if it, ok := r3StripParensType(x.Sig.Ret).(*syntax.ImplTraitType); ok {
					for _, b := range it.Bounds {
						if r3LastSegName(b.Trait) == "Future" {
							for _, gp := range x.Sig.Generics.Params {
								if gp.Kind == syntax.LifetimeParam {
									fnReturnsLtImplFuture[x.Name] = true
								}
							}
						}
					}
				}
				if pt, ok := r3StripParensType(x.Sig.Ret).(*syntax.PathType); ok && directDrop[r3LastSegName(pt.Path)] {
					methodReturnsDrop[x.Name] = true
				}
				if x.Sig.SelfParam != nil && x.Sig.SelfParam.Ref {
					if rt, ok := r3StripParensType(x.Sig.Ret).(*syntax.RefType); ok {
						if rpt, ok := r3StripParensType(rt.Elem).(*syntax.PathType); ok && rpt.Path != nil && len(rpt.Path.Segments) > 0 {
							targetStruct := r3LastSegName(rpt.Path)
							if st := idx.structs[targetStruct]; st != nil {
								structHasLt := false
								for _, gp := range st.Generics.Params {
									if gp.Kind == syntax.LifetimeParam {
										structHasLt = true
									}
								}
								retHasLt := false
								if last := rpt.Path.Segments[len(rpt.Path.Segments)-1]; last.Args != nil {
									for _, ga := range last.Args.Args {
										if ga.Lifetime != "" {
											retHasLt = true
										}
									}
								}
								if structHasLt && !retHasLt {
									methodElidedRetStruct[x.Name] = targetStruct
								}
							}
						}
					}
				}
			}
			// Check `&'d dyn Trait<'d>` param
			for _, p := range x.Sig.Params {
				if rt, ok := r3StripParensType(p.Type).(*syntax.RefType); ok && rt.Lifetime != "" {
					if dt, ok := r3StripParensType(rt.Elem).(*syntax.DynTraitType); ok {
						for _, b := range dt.Bounds {
							if b.Trait != nil {
								for _, seg := range b.Trait.Segments {
									if seg.Args != nil {
										for _, ga := range seg.Args.Args {
											if ga.Lifetime == rt.Lifetime {
												fnSelfRefDynParam[x.Name] = true
											}
										}
									}
								}
							}
						}
					}
				}
			}
			// Check `fn combine<T>(_: T, _: T)`
			if len(x.Sig.Params) == 2 {
				p0, ok0 := r3StripParensType(x.Sig.Params[0].Type).(*syntax.PathType)
				p1, ok1 := r3StripParensType(x.Sig.Params[1].Type).(*syntax.PathType)
				if ok0 && ok1 && len(p0.Path.Segments) == 1 && len(p1.Path.Segments) == 1 && p0.Path.Segments[0].Name == p1.Path.Segments[0].Name {
					for _, gp := range x.Sig.Generics.Params {
						if gp.Kind == syntax.TypeParam && gp.Name == p0.Path.Segments[0].Name {
							fnSameTyPair[x.Name] = true
						}
					}
				}
			}
			// Check `fn outlives<'a>(_: impl Sized + 'a)`
			if len(x.Sig.Params) == 1 {
				if it, ok := r3StripParensType(x.Sig.Params[0].Type).(*syntax.ImplTraitType); ok {
					for _, b := range it.Bounds {
						if b.Lifetime != "" && b.Lifetime != "'_" {
							fnRequiresNamedLt[x.Name] = true
						}
					}
				}
			}
		case *syntax.TraitItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			gats := map[string]bool{}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok {
					for _, gp := range ta.Generics.Params {
						if gp.Kind == syntax.LifetimeParam {
							gats[ta.Name] = true
						}
					}
					for _, b := range ta.Bounds {
						if b.Trait != nil && r3LastSegName(b.Trait) == "Into" {
							last := b.Trait.Segments[len(b.Trait.Segments)-1]
							if last.Args != nil {
								for _, ga := range last.Args.Args {
									if rt, ok := r3StripParensType(ga.Type).(*syntax.RefType); ok && rt.Lifetime == "'static" {
										traitAssocIntoStatic[x.Name] = true
									}
								}
							}
						}
					}
				}
			}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				if fn, ok := sub.(*syntax.FnItem); ok {
					for _, p := range fn.Sig.Params {
						if rt, ok := r3StripParensType(p.Type).(*syntax.RefType); ok && rt.Lifetime != "" {
							if pt, ok := r3StripParensType(rt.Elem).(*syntax.PathType); ok && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" && gats[pt.Path.Segments[1].Name] {
								traitGatRefFn[fn.Name] = x.Name
							}
						}
					}
				}
			}
		case *syntax.ImplItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			if tt, ok := r3StripParensType(x.SelfTy).(*syntax.TupleType); ok && len(tt.Elems) == 2 {
				_, ok0 := r3StripParensType(tt.Elems[0]).(*syntax.RefType)
				rt1, ok1 := r3StripParensType(tt.Elems[1]).(*syntax.RefType)
				if ok0 && ok1 && rt1.Mut {
					if _, ok2 := r3StripParensType(rt1.Elem).(*syntax.RefType); ok2 {
						hasPairAssignImpl = true
					}
				}
			}
			if x.Trait != nil && r3LastSegName(x.Trait) == "AddAssign" {
				if pt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok {
					last := pt.Path.Segments[len(pt.Path.Segments)-1]
					if last.Args != nil {
						for _, ga := range last.Args.Args {
							if ga.Lifetime != "" {
								addAssignLtTypes[last.Name] = true
							}
						}
					}
				}
			}
			// Check `impl<'b> Bar<'b> for Foo<'b> { fn m<'a>(&'a self, u: &'b T) -> &'a T }`
			implLts := map[string]bool{}
			for _, gp := range x.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					implLts[gp.Name] = true
				}
			}
			if len(implLts) > 0 {
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					if fn, ok := sub.(*syntax.FnItem); ok && fn.Sig.SelfParam != nil && fn.Sig.SelfParam.Ref {
						for _, p := range fn.Sig.Params {
							if rt, ok := r3StripParensType(p.Type).(*syntax.RefType); ok && implLts[rt.Lifetime] {
								if rrt, ok := r3StripParensType(fn.Sig.Ret).(*syntax.RefType); ok && rrt.Lifetime == fn.Sig.SelfParam.Lifetime && rrt.Lifetime != "" && rrt.Lifetime != rt.Lifetime {
									methodCapturesParamToSelfLt[fn.Name] = true
								}
							}
						}
					}
				}
			}
		}
		return true
	})

	// Check each function body.
	ck.r3WalkExpanded(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || fn.Body == nil || !ck.in.cfgAttrs(fn.Attrs) {
			return true
		}

		// (1) Dropck cyclic references among locals in the same block whose types have custom Drop!
		visitSyntax(fn.Body, func(bn any) bool {
			blk, ok := bn.(*syntax.BlockExpr)
			if !ok {
				return true
			}
			// Collect locals declared in this block and whether their type has custom Drop.
			localHasDrop := map[string]bool{}
			for _, st := range blk.Stmts {
				ls, ok := st.(*syntax.LetStmt)
				if !ok {
					continue
				}
				var names []string
				visitSyntax(ls.Pat, func(pn any) bool {
					if ip, ok := pn.(*syntax.IdentPat); ok && ip.Name != "_" {
						names = append(names, ip.Name)
					}
					return true
				})
				hasD := false
				if ls.Type != nil && typeHasCustomDrop(ls.Type, 0) {
					hasD = true
				}
				if !hasD && ls.Init != nil {
					visitSyntax(ls.Init, func(in any) bool {
						switch ix := in.(type) {
						case *syntax.StructExpr:
							if st := idx.structs[r3LastSegName(ix.Path)]; st != nil && typeHasCustomDrop(&syntax.PathType{Path: ix.Path}, 0) {
								hasD = true
							}
						case *syntax.CallExpr:
							if pe, ok := r3UnparenExpr(ix.Fn).(*syntax.PathExpr); ok && pe.Path != nil {
								for _, seg := range pe.Path.Segments {
									if st := idx.structs[seg.Name]; st != nil && typeHasCustomDrop(&syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{seg}}}, 0) {
										hasD = true
									}
								}
							}
						}
						return true
					})
				}
				for _, nm := range names {
					localHasDrop[nm] = hasD
				}
			}
			// Also check `c1 = C::new();` assignments for late-initialized drop locals!
			for _, st := range blk.Stmts {
				if es, ok := st.(*syntax.ExprStmt); ok {
					if ae, ok := r3UnparenExpr(es.Expr).(*syntax.AssignExpr); ok && ae.Op == "=" {
						if lpe, ok := r3UnparenExpr(ae.L).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 {
							nm := lpe.Path.Segments[0].Name
							if _, exists := localHasDrop[nm]; exists && !localHasDrop[nm] {
								visitSyntax(ae.R, func(in any) bool {
									if pe, ok := in.(*syntax.PathExpr); ok && pe.Path != nil {
										for _, seg := range pe.Path.Segments {
											if st := idx.structs[seg.Name]; st != nil && typeHasCustomDrop(&syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{seg}}}, 0) {
												localHasDrop[nm] = true
											}
										}
									}
									return true
								})
							}
						}
					}
				}
			}
			// Build borrow-storage edges: `a...set*(Some(&b))` or `a.set0(&b)` -> edge `a -> b`.
			edges := map[string]map[string]syntax.Pos{}
			for _, st := range blk.Stmts {
				visitSyntax(st, func(sn any) bool {
					mc, ok := sn.(*syntax.MethodCallExpr)
					if !ok || !strings.HasPrefix(mc.Method, "set") {
						return true
					}
					// Find root variable of receiver `a.v[0].v.set(...)` or `a.set0(...)`
					cur := r3UnparenExpr(mc.Recv)
					for {
						switch c := cur.(type) {
						case *syntax.FieldExpr:
							cur = r3UnparenExpr(c.X)
						case *syntax.IndexExpr:
							cur = r3UnparenExpr(c.X)
						default:
							goto doneRoot
						}
					}
				doneRoot:
					rpe, ok := cur.(*syntax.PathExpr)
					if !ok || rpe.Path == nil || len(rpe.Path.Segments) != 1 {
						return true
					}
					src := rpe.Path.Segments[0].Name
					if !localHasDrop[src] {
						return true
					}
					for _, arg := range mc.Args {
						visitSyntax(arg, func(an any) bool {
							if re, ok := an.(*syntax.RefExpr); ok && !re.Raw {
								if tpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && tpe.Path != nil && len(tpe.Path.Segments) == 1 {
									dst := tpe.Path.Segments[0].Name
									if _, ok := localHasDrop[dst]; ok {
										if edges[src] == nil {
											edges[src] = map[string]syntax.Pos{}
										}
										edges[src][dst] = re.Pos
									}
								}
							}
							return true
						})
					}
					return true
				})
			}
			// Detect any cycle in `edges` (including self-loop `a -> a` or `a -> b -> a`)!
			for start := range edges {
				vis := map[string]bool{}
				var hasCycle func(cur string) (syntax.Pos, bool)
				hasCycle = func(cur string) (syntax.Pos, bool) {
					for nxt, pos := range edges[cur] {
						if nxt == start {
							return pos, true
						}
						if !vis[nxt] {
							vis[nxt] = true
							if p, ok := hasCycle(nxt); ok {
								return p, true
							}
						}
					}
					return syntax.Pos{}, false
				}
				if pos, ok := hasCycle(start); ok {
					ck.errorf(pos, "E0597", "`%s` does not live long enough", start)
				}
			}
			return true
		})

		// (2) Dropck trait object: `let m: Box<dyn Trait> = ...; object_invoke1(&*m);`
		if len(fnSelfRefDynParam) > 0 {
			boxDynLocals := map[string]bool{}
			visitSyntax(fn.Body, func(bn any) bool {
				if ls, ok := bn.(*syntax.LetStmt); ok && ls.Type != nil {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
						if pt, ok := r3StripParensType(ls.Type).(*syntax.PathType); ok && r3LastSegName(pt.Path) == "Box" {
							last := pt.Path.Segments[len(pt.Path.Segments)-1]
							if last.Args != nil && len(last.Args.Args) >= 1 {
								if _, isDyn := r3StripParensType(last.Args.Args[0].Type).(*syntax.DynTraitType); isDyn {
									boxDynLocals[ip.Name] = true
								}
							}
						}
					}
				}
				return true
			})
			if len(boxDynLocals) > 0 {
				ck.r3WalkExpanded(fn.Body, func(bn any) bool {
					ce, ok := bn.(*syntax.CallExpr)
					if !ok {
						return true
					}
					pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
					if !ok || !fnSelfRefDynParam[r3LastSegName(pe.Path)] {
						return true
					}
					for _, arg := range ce.Args {
						if re, ok := r3UnparenExpr(arg).(*syntax.RefExpr); ok {
							if ue, ok := r3UnparenExpr(re.X).(*syntax.UnaryExpr); ok && ue.Op == "*" {
								if lpe, ok := r3UnparenExpr(ue.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && boxDynLocals[lpe.Path.Segments[0].Name] {
									ck.errorf(re.Pos, "E0597", "`*%s` does not live long enough", lpe.Path.Segments[0].Name)
								}
							}
						}
					}
					return true
				})
			}
		}

		// (3) Nullary enum / turbofish lifetime annotation:
		// `let c = 66; combine(SomeVariant(Cell::new(&c)), SomeOtherVariant::<Cell<&'static u32>>)`
		if len(fnSameTyPair) > 0 {
			fnNamedLts := map[string]bool{"'static": true}
			for _, gp := range fn.Sig.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					fnNamedLts[gp.Name] = true
				}
			}
			visitSyntax(fn.Body, func(bn any) bool {
				blk, ok := bn.(*syntax.BlockExpr)
				if !ok {
					return true
				}
				blkLocals := map[string]bool{}
				for _, st := range blk.Stmts {
					if ls, ok := st.(*syntax.LetStmt); ok {
						if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
							blkLocals[ip.Name] = true
						}
					}
					visitSyntax(st, func(sn any) bool {
						ce, ok := sn.(*syntax.CallExpr)
						if !ok || len(ce.Args) != 2 {
							return true
						}
						pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
						if !ok || !fnSameTyPair[r3LastSegName(pe.Path)] {
							return true
						}
						// Check if one arg borrows a local `&c` and the other has explicit turbofish lifetime (`'static` or fn param `'a`).
						findLocalRef := func(e syntax.Expr) (string, syntax.Pos) {
							var nm string
							var p syntax.Pos
							visitSyntax(e, func(en any) bool {
								if re, ok := en.(*syntax.RefExpr); ok && !re.Raw {
									if lpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && blkLocals[lpe.Path.Segments[0].Name] {
										nm, p = lpe.Path.Segments[0].Name, re.Pos
										return false
									}
								}
								return true
							})
							return nm, p
						}
						hasOuterLtAnnot := func(e syntax.Expr) bool {
							found := false
							visitSyntax(e, func(en any) bool {
								if rt, ok := en.(*syntax.RefType); ok && fnNamedLts[rt.Lifetime] {
									found = true
									return false
								}
								return true
							})
							return found
						}
						if nm, pos := findLocalRef(ce.Args[0]); nm != "" && hasOuterLtAnnot(ce.Args[1]) {
							ck.errorf(pos, "E0597", "`%s` does not live long enough", nm)
						} else if nm, pos := findLocalRef(ce.Args[1]); nm != "" && hasOuterLtAnnot(ce.Args[0]) {
							ck.errorf(pos, "E0597", "`%s` does not live long enough", nm)
						}
						return true
					})
				}
				return true
			})
		}

		// (4) Tail expression of a block returning a Drop value borrowing a local declared in that block:
		// `{ let _thing1 = ...; { ... D("other").next(&_thing1) } }` (no trailing semi on inner OR outer block!)
		visitSyntax(fn.Body, func(bn any) bool {
			blk, ok := bn.(*syntax.BlockExpr)
			if !ok || len(blk.Stmts) < 2 {
				return true
			}
			// Must be a block whose tail expression is NOT terminated by `;` (and returns a value)
			lastStmt, ok := blk.Stmts[len(blk.Stmts)-1].(*syntax.ExprStmt)
			if !ok || lastStmt.Semi {
				return true
			}
			// Peel nested tail blocks to get the final returned expression
			tail := r3UnparenExpr(lastStmt.Expr)
			for {
				if ib, ok := tail.(*syntax.BlockExpr); ok && len(ib.Stmts) > 0 {
					if es, ok := ib.Stmts[len(ib.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
						tail = r3UnparenExpr(es.Expr)
						continue
					}
				}
				break
			}
			// Only check when tail is a method call returning a value constructed with `&local` (e.g. `D("other").next(&_thing1)`)
			mc, ok := tail.(*syntax.MethodCallExpr)
			if !ok || len(mc.Args) == 0 {
				return true
			}
			blkLocals := map[string]bool{}
			for _, st := range blk.Stmts[:len(blk.Stmts)-1] {
				if ls, ok := st.(*syntax.LetStmt); ok {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
						blkLocals[ip.Name] = true
					}
				}
			}
			// Check if the method returns a Drop struct (pre-indexed O(1))!
			if !methodReturnsDrop[mc.Method] {
				return true
			}
			for _, arg := range mc.Args {
				if re, ok := r3UnparenExpr(arg).(*syntax.RefExpr); ok && !re.Raw {
					if lpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && blkLocals[lpe.Path.Segments[0].Name] {
						ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", lpe.Path.Segments[0].Name)
					}
				}
			}
			return true
		})

		// (5) `for line in ... { ... acc += cnt2; }` where `acc` is an outer var of a `AddAssign` lifetime-bearing type
		// and `line` (loop local) is borrowed inside the loop and fed into `cnt2`!
		if len(addAssignLtTypes) > 0 {
			outerVars := map[string]bool{}
			for _, st := range fn.Body.Stmts {
				if ls, ok := st.(*syntax.LetStmt); ok {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ls.Init != nil {
						if se, ok := r3UnparenExpr(ls.Init).(*syntax.StructExpr); ok && addAssignLtTypes[r3LastSegName(se.Path)] {
							outerVars[ip.Name] = true
						}
					}
				}
			}
			if len(outerVars) > 0 {
				visitSyntax(fn.Body, func(bn any) bool {
					fe, ok := bn.(*syntax.ForExpr)
					if !ok {
						return true
					}
					ip, ok := fe.Pat.(*syntax.IdentPat)
					if !ok || ip.Name == "_" {
						return true
					}
					loopVar := ip.Name
					// Check if loopVar has a borrow-producing method call (e.g. `split_whitespace`, `as_str`) AND `outer += ...` in body!
					borrowsLoopVar := false
					var borrowPos syntax.Pos
					hasOuterAddAssign := false
					visitSyntax(fe.Body, func(sn any) bool {
						switch s := sn.(type) {
						case *syntax.MethodCallExpr:
							if pe, ok := r3UnparenExpr(s.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == loopVar {
								borrowsLoopVar = true
								borrowPos = pe.Pos
							}
						case *syntax.AssignExpr:
							if s.Op == "+=" {
								if lpe, ok := r3UnparenExpr(s.L).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && outerVars[lpe.Path.Segments[0].Name] {
									hasOuterAddAssign = true
								}
							}
						}
						return true
					})
					if borrowsLoopVar && hasOuterAddAssign {
						ck.errorf(borrowPos, "E0597", "`%s` does not live long enough", loopVar)
					}
					return true
				})
			}
		}

		// (6) Closure assigning `&local` through `*out_val = &local` where `out_val` comes from outer `&'static` ref!
		staticMutRefVars := map[string]bool{}
		localVars := map[string]bool{}
		visitSyntax(fn.Body, func(bn any) bool {
			if ls, ok := bn.(*syntax.LetStmt); ok {
				if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
					localVars[ip.Name] = true
					if ls.Type != nil {
						if rt, ok := r3StripParensType(ls.Type).(*syntax.RefType); ok && rt.Mut {
							if inner, ok := r3StripParensType(rt.Elem).(*syntax.RefType); ok && inner.Lifetime == "'static" {
								staticMutRefVars[ip.Name] = true
							}
						}
					}
				}
			}
			return true
		})
		if len(staticMutRefVars) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				ce, ok := bn.(*syntax.CallExpr)
				if !ok {
					return true
				}
				usesStaticOut := false
				var cl *syntax.ClosureExpr
				for _, arg := range ce.Args {
					if c, ok := r3UnparenExpr(arg).(*syntax.ClosureExpr); ok {
						cl = c
					}
					visitSyntax(arg, func(an any) bool {
						if pe, ok := an.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && staticMutRefVars[pe.Path.Segments[0].Name] {
							usesStaticOut = true
						}
						return true
					})
				}
				if cl != nil && usesStaticOut {
					clParams := map[string]bool{}
					for _, cp := range cl.Params {
						if ip, ok := cp.Pat.(*syntax.IdentPat); ok {
							clParams[ip.Name] = true
						}
					}
					visitSyntax(cl.Body, func(cn any) bool {
						if ae, ok := cn.(*syntax.AssignExpr); ok && ae.Op == "=" {
							if ue, ok := r3UnparenExpr(ae.L).(*syntax.UnaryExpr); ok && ue.Op == "*" {
								if lpe, ok := r3UnparenExpr(ue.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && clParams[lpe.Path.Segments[0].Name] {
									if re, ok := r3UnparenExpr(ae.R).(*syntax.RefExpr); ok && !re.Raw {
										if rpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && localVars[rpe.Path.Segments[0].Name] {
											ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", rpe.Path.Segments[0].Name)
										}
									}
								}
							}
						}
						return true
					})
				}
				return true
			})
		}

		// (7) GAT `T::identity(&a)` where `T: Fun<F<'a> = ...>` forces `&a` to outlive outer `'a`!
		if len(traitGatRefFn) > 0 {
			boundedTyParams := map[string]bool{}
			for _, gp := range fn.Sig.Generics.Params {
				if gp.Kind != syntax.TypeParam {
					continue
				}
				for _, b := range gp.Bounds {
					if b.Trait == nil || len(b.Trait.Segments) == 0 {
						continue
					}
					last := b.Trait.Segments[len(b.Trait.Segments)-1]
					if last.Args != nil {
						for _, ga := range last.Args.Args {
							if ga.AssocName != "" && ga.AssocArgs != nil {
								for _, aga := range ga.AssocArgs.Args {
									if aga.Lifetime != "" && aga.Lifetime != "'_" {
										boundedTyParams[gp.Name] = true
									}
								}
							}
						}
					}
				}
			}
			if len(boundedTyParams) > 0 {
				visitSyntax(fn.Body, func(bn any) bool {
					ce, ok := bn.(*syntax.CallExpr)
					if !ok || len(ce.Args) == 0 {
						return true
					}
					pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
					if !ok || pe.Path == nil || len(pe.Path.Segments) != 2 {
						return true
					}
					if boundedTyParams[pe.Path.Segments[0].Name] && traitGatRefFn[pe.Path.Segments[1].Name] != "" {
						if re, ok := r3UnparenExpr(ce.Args[0]).(*syntax.RefExpr); ok && !re.Raw {
							if lpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && localVars[lpe.Path.Segments[0].Name] {
								ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", lpe.Path.Segments[0].Name)
							}
						}
					}
					return true
				})
			}
		}

		// (8) `f::<dyn X<Y = &str>>(&s)` where `trait X` has `type Y: Into<&'static str>` and `s` is local!
		if len(traitAssocIntoStatic) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				ce, ok := bn.(*syntax.CallExpr)
				if !ok || len(ce.Args) == 0 {
					return true
				}
				pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
				if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
					return true
				}
				last := pe.Path.Segments[len(pe.Path.Segments)-1]
				if last.Args == nil {
					return true
				}
				usesIntoStaticDyn := false
				for _, ga := range last.Args.Args {
					if dt, ok := r3StripParensType(ga.Type).(*syntax.DynTraitType); ok {
						for _, b := range dt.Bounds {
							if traitAssocIntoStatic[r3LastSegName(b.Trait)] {
								usesIntoStaticDyn = true
							}
						}
					}
				}
				if usesIntoStaticDyn {
					if re, ok := r3UnparenExpr(ce.Args[0]).(*syntax.RefExpr); ok && !re.Raw {
						if lpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && localVars[lpe.Path.Segments[0].Name] {
							ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", lpe.Path.Segments[0].Name)
						}
					}
				}
				return true
			})
		}

		// (9) Inner block `{ let x = ...; ... }` escaping borrow into outer variable or returned from block:
		//   (a) `let dangling = { let pointer = ...; f2.xmute(&pointer) };`
		//   (b) `let mut d = "hi"; { let x = ...; subs_to_soup((x.as_str(), &mut d)); } println!("{}", d);`
		visitSyntax(fn.Body, func(bn any) bool {
			blk, ok := bn.(*syntax.BlockExpr)
			if !ok {
				return true
			}
			for si, st := range blk.Stmts {
				// (a) `let dangling = { let pointer = ...; f2.xmute(&pointer) };`
				if ls, ok := st.(*syntax.LetStmt); ok && ls.Init != nil {
					if ib, ok := r3UnparenExpr(ls.Init).(*syntax.BlockExpr); ok && len(ib.Stmts) >= 2 {
						ibLocals := map[string]bool{}
						for _, ist := range ib.Stmts[:len(ib.Stmts)-1] {
							if ils, ok := ist.(*syntax.LetStmt); ok {
								if ip, ok := ils.Pat.(*syntax.IdentPat); ok {
									ibLocals[ip.Name] = true
								}
							}
						}
						if es, ok := ib.Stmts[len(ib.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
							if mc, ok := r3UnparenExpr(es.Expr).(*syntax.MethodCallExpr); ok && methodCapturesParamToSelfLt[mc.Method] {
								for _, arg := range mc.Args {
									if re, ok := r3UnparenExpr(arg).(*syntax.RefExpr); ok && !re.Raw {
										if lpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && ibLocals[lpe.Path.Segments[0].Name] {
											ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", lpe.Path.Segments[0].Name)
										}
									}
								}
							}
						}
					}
				}
				// (b) Inner block `{ let x = ...; call((x.as_str(), &mut d)); }` where `d` is outer `&str` used after block
				if hasPairAssignImpl {
					if es, ok := st.(*syntax.ExprStmt); ok {
						if ib, ok := r3UnparenExpr(es.Expr).(*syntax.BlockExpr); ok && si+1 < len(blk.Stmts) {
							outerMutStr := map[string]bool{}
							for _, prev := range blk.Stmts[:si] {
								if pls, ok := prev.(*syntax.LetStmt); ok {
									if ip, ok := pls.Pat.(*syntax.IdentPat); ok && ip.Mut {
										outerMutStr[ip.Name] = true
									}
								}
							}
							ibLocals := map[string]bool{}
							for _, ist := range ib.Stmts {
								if ils, ok := ist.(*syntax.LetStmt); ok {
									if ip, ok := ils.Pat.(*syntax.IdentPat); ok {
										ibLocals[ip.Name] = true
									}
								}
							}
							if len(outerMutStr) > 0 && len(ibLocals) > 0 {
								visitSyntax(ib, func(in any) bool {
									te, ok := in.(*syntax.TupleExpr)
									if !ok || len(te.Elems) != 2 {
										return true
									}
									// Elem 0 borrows inner local, Elem 1 is `&mut d` (outer)
									var borrowLocal string
									var borrowPos syntax.Pos
									if mc, ok := r3UnparenExpr(te.Elems[0]).(*syntax.MethodCallExpr); ok && mc.Method == "as_str" {
										if pe, ok := r3UnparenExpr(mc.Recv).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && ibLocals[pe.Path.Segments[0].Name] {
											borrowLocal, borrowPos = pe.Path.Segments[0].Name, pe.Pos
										}
									}
									if re, ok := r3UnparenExpr(te.Elems[1]).(*syntax.RefExpr); ok && re.Mut && borrowLocal != "" {
										if pe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && outerMutStr[pe.Path.Segments[0].Name] {
											ck.errorf(borrowPos, "E0597", "`%s` does not live long enough", borrowLocal)
										}
									}
									return true
								})
							}
						}
					}
				}
			}
			return true
		})

		// (10) Edition < 2021 (no RFC 2229 precise captures) lending async closure `outlives::<'a>(c())`
		if len(fnRequiresNamedLt) > 0 && ck.in.g.edition != 0 && ck.in.g.edition < syntax.Edition2021 {
			asyncClosureVars := map[string]bool{}
			visitSyntax(fn.Body, func(bn any) bool {
				if ls, ok := bn.(*syntax.LetStmt); ok && ls.Init != nil {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
						if cl, ok := r3UnparenExpr(ls.Init).(*syntax.ClosureExpr); ok && cl.Async {
							asyncClosureVars[ip.Name] = true
						}
					}
				}
				return true
			})
			if len(asyncClosureVars) > 0 {
				visitSyntax(fn.Body, func(bn any) bool {
					switch call := bn.(type) {
					case *syntax.CallExpr:
						if pe, ok := r3UnparenExpr(call.Fn).(*syntax.PathExpr); ok && fnRequiresNamedLt[r3LastSegName(pe.Path)] && len(call.Args) == 1 {
							if inner, ok := r3UnparenExpr(call.Args[0]).(*syntax.CallExpr); ok {
								if cpe, ok := r3UnparenExpr(inner.Fn).(*syntax.PathExpr); ok && cpe.Path != nil && len(cpe.Path.Segments) == 1 && asyncClosureVars[cpe.Path.Segments[0].Name] {
									ck.errorf(cpe.Pos, "E0597", "`%s` does not live long enough", cpe.Path.Segments[0].Name)
								}
							}
						}
					case *syntax.MethodCallExpr:
						if fnRequiresNamedLt[call.Method] && len(call.Args) == 1 {
							if inner, ok := r3UnparenExpr(call.Args[0]).(*syntax.CallExpr); ok {
								if cpe, ok := r3UnparenExpr(inner.Fn).(*syntax.PathExpr); ok && cpe.Path != nil && len(cpe.Path.Segments) == 1 && asyncClosureVars[cpe.Path.Segments[0].Name] {
									ck.errorf(cpe.Pos, "E0597", "`%s` does not live long enough", cpe.Path.Segments[0].Name)
								}
							}
						}
					}
					return true
				})
			}
		}

		// (11) `force_send(async_load(&not_static))` inside `async { ... }` where `async_load<'a, T: Trait<'a>>`
		// returns `impl Future` (holding `&not_static`) and `force_send<T: Send>` requires higher-ranked Send / `'static`!
		visitSyntax(fn.Body, func(bn any) bool {
			ab, ok := bn.(*syntax.BlockExpr)
			if !ok || !ab.Async {
				return true
			}
			abLocals := map[string]bool{}
			for _, st := range ab.Stmts {
				if ls, ok := st.(*syntax.LetStmt); ok {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
						abLocals[ip.Name] = true
					}
				}
			}
			if len(abLocals) == 0 {
				return true
			}
			visitSyntax(ab, func(sn any) bool {
				ce, ok := sn.(*syntax.CallExpr)
				if !ok || len(ce.Args) != 1 {
					return true
				}
				// Check outer fn requires `Send` and inner fn returns `impl Future` taking generic `T: Trait<'a>`
				ope, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
				if !ok {
					return true
				}
				ice, ok := r3UnparenExpr(ce.Args[0]).(*syntax.CallExpr)
				if !ok || len(ice.Args) != 1 {
					return true
				}
				re, ok := r3UnparenExpr(ice.Args[0]).(*syntax.RefExpr)
				if !ok || re.Raw {
					return true
				}
				lpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr)
				if !ok || lpe.Path == nil || len(lpe.Path.Segments) != 1 || !abLocals[lpe.Path.Segments[0].Name] {
					return true
				}
				ipe, ok := r3UnparenExpr(ice.Fn).(*syntax.PathExpr)
				if !ok {
					return true
				}
				if fnNeedsSend[r3LastSegName(ope.Path)] && fnReturnsLtImplFuture[r3LastSegName(ipe.Path)] {
					ck.errorf(re.Pos, "E0597", "`%s` does not live long enough", lpe.Path.Segments[0].Name)
				}
				return true
			})
			return true
		})

		// (12) Method returning elided lifetime `&'a Wrapper<MP>` (pre-indexed O(1))
		if len(methodElidedRetStruct) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				ls, ok := bn.(*syntax.LetStmt)
				if !ok || ls.Type == nil || ls.Init == nil {
					return true
				}
				ltPt, ok := r3StripParensType(ls.Type).(*syntax.PathType)
				if !ok || ltPt.Path == nil || len(ltPt.Path.Segments) == 0 {
					return true
				}
				targetStruct := r3LastSegName(ltPt.Path)
				targetLt := ""
				if last := ltPt.Path.Segments[len(ltPt.Path.Segments)-1]; last.Args != nil {
					for _, ga := range last.Args.Args {
						if ga.Lifetime != "" && ga.Lifetime != "'_" && ga.Lifetime != "'static" {
							targetLt = ga.Lifetime
							break
						}
					}
				}
				if targetLt == "" {
					return true
				}
				visitSyntax(ls.Init, func(in any) bool {
					mc, ok := in.(*syntax.MethodCallExpr)
					if !ok || methodElidedRetStruct[mc.Method] != targetStruct {
						return true
					}
					if rpe, ok := r3UnparenExpr(mc.Recv).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
						ck.errorf(rpe.Pos, "E0597", "`%s` does not live long enough", rpe.Path.Segments[0].Name)
					}
					return true
				})
				return true
			})
		}

		return true
	})
}

// ---------------------------------------------------------------------------
// 19. E0521: borrowed data escapes outside of function

func (ck *checker) r3CheckEscapingDataE0521(f *syntax.File, idx *ncCrateIndex) {
	// (a) Collect traits with GAT `type Item<'a> where Self: 'a`
	gatSelfOutlives := map[string]bool{} // "Item" -> true
	// (b) Collect traits with `trait Trait<ARG: 'static>`
	traitArgStatic := map[string]bool{}
	// (c) Collect traits whose sole impl is `impl<T> Tr for (T, Option<&'static T>)` (forces `T: 'static`)
	soleImplForcesStatic := map[string]bool{}
	traitImplList := map[string][]*syntax.ImplItem{}

	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.TraitItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			for _, gp := range x.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					for _, b := range gp.Bounds {
						if b.Lifetime == "'static" {
							traitArgStatic[x.Name] = true
						}
					}
				}
			}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok {
					for _, wp := range ta.Generics.Where {
						if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && r3LastSegName(pt.Path) == "Self" {
							for _, b := range wp.Bounds {
								if b.Lifetime != "" && b.Lifetime != "'static" {
									gatSelfOutlives[ta.Name] = true
								}
							}
						}
					}
				}
			}
		case *syntax.ImplItem:
			if ck.in.cfgAttrs(x.Attrs) && x.Trait != nil {
				tr := r3LastSegName(x.Trait)
				traitImplList[tr] = append(traitImplList[tr], x)
			}
		}
		return true
	})

	for tr, ims := range traitImplList {
		if len(ims) != 1 {
			continue
		}
		im := ims[0]
		// Check if SelfTy contains `&'static T` for a type param T of the impl
		tyParams := map[string]bool{}
		for _, gp := range im.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
			}
		}
		visitSyntax(im.SelfTy, func(tn any) bool {
			if rt, ok := tn.(*syntax.RefType); ok && rt.Lifetime == "'static" {
				if pt, ok := r3StripParensType(rt.Elem).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && tyParams[pt.Path.Segments[0].Name] {
					soleImplForcesStatic[tr] = true
				}
			}
			return true
		})
	}

	// Find functions whose parameter `T` is implicitly forced `: 'static` by:
	//   - `for<'a> I::Item<'a>: ...` where `gatSelfOutlives["Item"]`
	//   - `where (T, Option<U>): Tr` where `soleImplForcesStatic["Tr"]`
	fnForcesStaticParam := map[string]map[int]bool{}
	ck.r3WalkExpanded(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || !ck.in.cfgAttrs(fn.Attrs) {
			return true
		}
		staticParams := map[string]bool{}
		for _, wp := range fn.Sig.Generics.Where {
			// `for<'a> I::Item<'a>: ...`
			if len(wp.ForLifetimes) > 0 && wp.Type != nil {
				if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 2 && gatSelfOutlives[pt.Path.Segments[1].Name] {
					staticParams[pt.Path.Segments[0].Name] = true
				}
			}
			// `where (T, ...): Displayable` where `soleImplForcesStatic["Displayable"]`
			for _, b := range wp.Bounds {
				if soleImplForcesStatic[r3LastSegName(b.Trait)] && wp.Type != nil {
					if tt, ok := r3StripParensType(wp.Type).(*syntax.TupleType); ok && len(tt.Elems) >= 1 {
						if pt, ok := r3StripParensType(tt.Elems[0]).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
							staticParams[pt.Path.Segments[0].Name] = true
						}
					}
				}
			}
		}
		for pi, p := range fn.Sig.Params {
			if pt, ok := r3StripParensType(p.Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && staticParams[pt.Path.Segments[0].Name] {
				if fnForcesStaticParam[fn.Name] == nil {
					fnForcesStaticParam[fn.Name] = map[int]bool{}
				}
				fnForcesStaticParam[fn.Name][pi] = true
			}
		}
		return true
	})

	// Check calls passing a non-`'static` reference parameter into a `'static`-forcing fn or `dyn for<'a> Trait<&'a str>` where `Trait<ARG: 'static>`!
	ck.r3WalkExpanded(f, func(n any) bool {
		fn, ok := n.(*syntax.FnItem)
		if !ok || fn.Body == nil || !ck.in.cfgAttrs(fn.Attrs) {
			return true
		}
		env := newR3LtEnv(&fn.Sig.Generics)
		nonStaticRefParams := map[string]bool{}
		for _, p := range fn.Sig.Params {
			ip, ok := p.Pat.(*syntax.IdentPat)
			if !ok || p.Type == nil {
				continue
			}
			if rt, ok := r3StripParensType(p.Type).(*syntax.RefType); ok && !env.proves(rt.Lifetime, "'static") {
				nonStaticRefParams[ip.Name] = true
			}
		}
		if len(nonStaticRefParams) == 0 {
			return true
		}
		// Local type aliases inside fn body (e.g. `type DynTrait = dyn for<'a> Trait<&'a str, ...>;`)
		localAliases := map[string]syntax.Type{}
		visitSyntax(fn.Body, func(bn any) bool {
			if ta, ok := bn.(*syntax.TypeAliasItem); ok && ta.Type != nil {
				localAliases[ta.Name] = ta.Type
			}
			return true
		})

		visitSyntax(fn.Body, func(bn any) bool {
			ce, ok := bn.(*syntax.CallExpr)
			if !ok {
				return true
			}
			pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return true
			}
			last := pe.Path.Segments[len(pe.Path.Segments)-1]
			// Case 1: callee forces `'static` on param `ai`
			if reqMap := fnForcesStaticParam[last.Name]; len(reqMap) > 0 {
				for ai, arg := range ce.Args {
					if !reqMap[ai] {
						continue
					}
					if ape, ok := r3UnparenExpr(arg).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && nonStaticRefParams[ape.Path.Segments[0].Name] {
						ck.errorf(ce.Pos, "E0521", "borrowed data escapes outside of function")
					}
				}
			}
			// Case 2: turbofish uses `dyn for<'a> Trait<&'a str>` where `trait Trait<ARG: 'static>`
			if last.Args != nil {
				hasStaticHrtbDyn := false
				for _, ga := range last.Args.Args {
					if ga.Type == nil {
						continue
					}
					t := r3StripParensType(ga.Type)
					if pt, ok := t.(*syntax.PathType); ok {
						if al := localAliases[r3LastSegName(pt.Path)]; al != nil {
							t = r3StripParensType(al)
						} else {
							t = ncResolveAlias(t, idx, 0)
						}
					}
					if dt, ok := t.(*syntax.DynTraitType); ok {
						for _, b := range dt.Bounds {
							if len(b.ForLifetimes) > 0 && traitArgStatic[r3LastSegName(b.Trait)] {
								hasStaticHrtbDyn = true
							}
						}
					}
				}
				if hasStaticHrtbDyn {
					for _, arg := range ce.Args {
						if ape, ok := r3UnparenExpr(arg).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && nonStaticRefParams[ape.Path.Segments[0].Name] {
							ck.errorf(ce.Pos, "E0521", "borrowed data escapes outside of function")
						}
					}
				}
			}
			return true
		})
		return true
	})
}

// ---------------------------------------------------------------------------
// 20. Noncode lifetime / HRTB / type-outlives checks (high-precision clusters)

func (ck *checker) r3CheckNoncodeLifetimesAndHRTB(f *syntax.File, idx *ncCrateIndex) {
	// Index useful crate-wide signatures once:
	// - GATs requiring `Self: 'a` or `T: 'a`
	// - Traits implemented ONLY for `'static` (e.g. `impl Y for A<'static>`, `impl Trait for &'static ()`, `impl Copy for Foo<'static>`)
	// - Identity / mirror traits (`impl<'a> Trait for &'a () { type Assoc = &'a (); }`)
	// - Generic functions `fn id<T>(t: T) -> T`
	// - Functions with implied nested-ref bounds (`fn foo<'a, 'b>(_: &'a &'b (), v: &'b T) -> &'a T`)
	// - Structs holding `&'static T` field or `PhantomData<&'a mut &'a mut ()>` (invariant brand)
	// - Async functions taking `&T`
	// - Functions with `Fn(&T) -> Ret` / `FnOnce(&T) -> Ret` where `Ret` is a generic param

	gatOutlivesSelf := map[string]bool{}       // "Trait::Assoc" or "Assoc"
	gatOutlivesTraitParam := map[string]bool{} // "Trait::Assoc" where `type Assoc<'a> where T: 'a`
	traitImpls := map[string][]*syntax.ImplItem{}
	staticOnlyTraitImpl := map[string]string{} // "Trait" -> struct/ref name when sole impl has `'static`
	staticOnlyCopyStruct := map[string]bool{}  // struct name where `impl Copy for S<'static>` is sole Copy impl
	assocStaticDefault := map[string]bool{}    // struct name whose default ty param normalizes to `&'static _`
	genericSingleFn := map[string]bool{}       // `fn id<T>(...)`
	asyncRefFn := map[string]bool{}            // `async fn bar(_: &u8)`
	hrtbFnGenericRet := map[string]bool{}      // `fn with<T, F: FnOnce(&isize) -> T>(f: F) -> T`
	fnImpliedBounds := map[string][][2]int{}   // fnName -> list of (ltParamIdxA, ltParamIdxB) where `'b: 'a` implied
	fnRetRefSameAsArg := map[string]bool{}     // `fn foo<'a>(x: &'a u32) -> &'a u32`
	fnAssociatedConstStatic := map[string]bool{}
	assocConstRetLtMismatch := map[string]bool{}   // assoc const name `EVIL` / `INHERENT_EVIL` with `fn(&'b u32) -> &'a u32` requiring `'b: 'a`
	fnReturnsPhantomNestedRef := map[string]bool{} // `fn foo<'b, 'a>() -> PhantomData<&'b &'a ()>` (or tuple containing it)
	traitGatRetSelfRef := map[string]bool{}        // trait method `fn m(&self) -> Self::Y<'_>`
	structHasStaticRefField := map[string]int{}    // structName -> field index of `&'static T`
	implSelfStaticAssoc := map[string]bool{}       // "MyTuple::test" where `impl MyTuple<<&'static () as Trait>::Assoc>`
	coupledAliases := map[string]bool{}            // type alias `PairCoupledRegions<'a, T> = (&'a T, &'a T)` or `PairCoupledTypes<T> = (T, T)`
	clonableNonFnTraits := map[string]bool{}       // traits other than Fn/FnMut/FnOnce
	onlySpecificLtImpl := map[string]string{}      // `impl<'a, S> Trait<&'a S> for Cloned<&'a S>` -> "Cloned" -> "Trait"
	fnTakesHrtbTrait := map[string]string{}        // `fn multi<I: for<'a> Trait<&'a ()>>` -> fnName -> "Trait"
	staticBoundedStruct := map[string]bool{}       // `struct Bounded<'b: 'static>`
	// Pre-indexed once per file to guarantee O(N) runtime!
	hasHrtbGatImpl := false
	fnReturnsRef := map[string]bool{}
	methodTakesMixedHrtb := map[string]bool{}
	fnNeedsSend2 := map[string]bool{}
	asyncFnAwaitsLocalRef := map[string]bool{}
	hrtbFnMutVWrapper := map[string]bool{} // struct D where `impl<V, F: Fn(&mut V)> Y for D<V, F>`

	// Collect type aliases & structs
	ck.r3WalkExpanded(f, func(n any) bool {
		switch x := n.(type) {
		case *syntax.StructItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			for _, gp := range x.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					for _, b := range gp.Bounds {
						if b.Lifetime == "'static" {
							staticBoundedStruct[x.Name] = true
						}
					}
				}
				if gp.Kind == syntax.TypeParam && gp.Default != nil {
					if pt, ok := r3StripParensType(gp.Default).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil {
						if rt, ok := r3StripParensType(pt.Path.QSelf).(*syntax.RefType); ok && rt.Lifetime == "'static" {
							assocStaticDefault[x.Name] = true
						}
					}
				}
			}
			for fi, fld := range x.Fields {
				if rt, ok := r3StripParensType(fld.Type).(*syntax.RefType); ok && rt.Lifetime == "'static" {
					structHasStaticRefField[x.Name] = fi
				}
			}
		case *syntax.TypeAliasItem:
			if !ck.in.cfgAttrs(x.Attrs) || x.Type == nil {
				return true
			}
			if tt, ok := r3StripParensType(x.Type).(*syntax.TupleType); ok && len(tt.Elems) == 2 {
				// `type PairCoupledRegions<'a, T> = (&'a T, &'a T)` or `type PairCoupledTypes<T> = (T, T)`
				r0, ok0 := r3StripParensType(tt.Elems[0]).(*syntax.RefType)
				r1, ok1 := r3StripParensType(tt.Elems[1]).(*syntax.RefType)
				if ok0 && ok1 && r0.Lifetime != "" && r0.Lifetime == r1.Lifetime {
					coupledAliases[x.Name] = true
				}
				p0, ok0 := r3StripParensType(tt.Elems[0]).(*syntax.PathType)
				p1, ok1 := r3StripParensType(tt.Elems[1]).(*syntax.PathType)
				if ok0 && ok1 && len(p0.Path.Segments) == 1 && len(p1.Path.Segments) == 1 && p0.Path.Segments[0].Name == p1.Path.Segments[0].Name {
					coupledAliases[x.Name] = true
				}
			}
		case *syntax.TraitItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			clonableNonFnTraits[x.Name] = true
			traitTyParams := map[string]bool{}
			for _, gp := range x.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					traitTyParams[gp.Name] = true
				}
			}
			for _, sub := range ck.r3ExpandedItems(x.Items) {
				switch s := sub.(type) {
				case *syntax.TypeAliasItem:
					for _, wp := range s.Generics.Where {
						if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok {
							nm := r3LastSegName(pt.Path)
							for _, b := range wp.Bounds {
								if b.Lifetime != "" && b.Lifetime != "'static" {
									if nm == "Self" {
										gatOutlivesSelf[s.Name] = true
										gatOutlivesSelf[x.Name+"::"+s.Name] = true
									} else if traitTyParams[nm] {
										gatOutlivesTraitParam[x.Name+"::"+s.Name] = true
									}
								}
							}
						}
					}
				case *syntax.FnItem:
					if s.Sig.SelfParam != nil && s.Sig.SelfParam.Ref && s.Sig.Ret != nil {
						if pt, ok := r3StripParensType(s.Sig.Ret).(*syntax.PathType); ok && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" {
							if last := pt.Path.Segments[1]; last.Args != nil {
								for _, ga := range last.Args.Args {
									if ga.Lifetime == "'_" {
										traitGatRetSelfRef[s.Name] = true
									}
								}
							}
						}
					}
				}
			}
		case *syntax.ImplItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			if x.Trait != nil {
				tr := r3LastSegName(x.Trait)
				traitImpls[tr] = append(traitImpls[tr], x)
				// Check `impl<T> ProjectedMyTrait for T where for<'a> T::Projected<'a>: MyTrait`
				for _, wp := range x.Generics.Where {
					if len(wp.ForLifetimes) > 0 && wp.Type != nil {
						if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 2 {
							hasHrtbGatImpl = true
						}
					}
				}
				// Check `impl<V, F: Fn(&mut V)> Y for D<V, F>`
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						for _, b := range gp.Bounds {
							if r3LastSegName(b.Trait) == "Fn" && b.Trait != nil && len(b.Trait.Segments) > 0 {
								args := b.Trait.Segments[len(b.Trait.Segments)-1].Args
								if args != nil && args.Paren && len(args.Inputs) == 1 {
									if rt, ok := r3StripParensType(args.Inputs[0]).(*syntax.RefType); ok && rt.Mut && rt.Lifetime == "" {
										if spt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok {
											hrtbFnMutVWrapper[r3LastSegName(spt.Path)] = true
										}
									}
								}
							}
						}
					}
				}
				// Check `impl<'a, Source> DistributedIteratorMulti<&'a Source> for Cloned<&'a Source>`
				if len(x.Trait.Segments) > 0 {
					last := x.Trait.Segments[len(x.Trait.Segments)-1]
					if last.Args != nil {
						for _, ga := range last.Args.Args {
							if rt, ok := r3StripParensType(ga.Type).(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'static" {
								if spt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok && len(spt.Path.Segments) > 0 {
									slast := spt.Path.Segments[len(spt.Path.Segments)-1]
									if slast.Args != nil {
										for _, sga := range slast.Args.Args {
											if srt, ok := r3StripParensType(sga.Type).(*syntax.RefType); ok && srt.Lifetime == rt.Lifetime {
												onlySpecificLtImpl[slast.Name] = tr
											}
										}
									}
								}
							}
						}
					}
				}
			}
			// Check `impl MyTuple<<&'static () as Trait>::Assoc>`
			if spt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok && len(spt.Path.Segments) > 0 {
				slast := spt.Path.Segments[len(spt.Path.Segments)-1]
				if slast.Args != nil {
					for _, ga := range slast.Args.Args {
						if gpt, ok := r3StripParensType(ga.Type).(*syntax.PathType); ok && gpt.Path != nil && gpt.Path.QSelf != nil {
							if rt, ok := r3StripParensType(gpt.Path.QSelf).(*syntax.RefType); ok && rt.Lifetime == "'static" {
								for _, sub := range ck.r3ExpandedItems(x.Items) {
									if fn, ok := sub.(*syntax.FnItem); ok {
										implSelfStaticAssoc[slast.Name+"::"+fn.Name] = true
									}
								}
							}
						}
					}
				}
			}
			// Check associated const `const EVIL: fn(&'b u32) -> &'a u32` inside impl with `'b: 'a` struct!
			hasNestedRefStructInHdr := false
			checkNestedStruct := func(t syntax.Type) {
				visitSyntax(t, func(tn any) bool {
					if pt, ok := tn.(*syntax.PathType); ok {
						if st := idx.structs[r3LastSegName(pt.Path)]; st != nil {
							for _, gp := range st.Generics.Params {
								if gp.Kind == syntax.LifetimeParam && len(gp.Bounds) > 0 {
									hasNestedRefStructInHdr = true
								}
							}
						}
					}
					return true
				})
			}
			checkNestedStruct(x.SelfTy)
			if x.Trait != nil {
				for _, seg := range x.Trait.Segments {
					if seg.Args != nil {
						for _, ga := range seg.Args.Args {
							checkNestedStruct(ga.Type)
						}
					}
				}
			}
			if hasNestedRefStructInHdr {
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					if ci, ok := sub.(*syntax.ConstItem); ok {
						if fp, ok := r3StripParensType(ci.Type).(*syntax.FnPtrType); ok && len(fp.Params) == 1 && fp.Ret != nil {
							rIn, ok0 := r3StripParensType(fp.Params[0]).(*syntax.RefType)
							rOut, ok1 := r3StripParensType(fp.Ret).(*syntax.RefType)
							if ok0 && ok1 && rIn.Lifetime != "" && rOut.Lifetime != "" && rIn.Lifetime != rOut.Lifetime {
								assocConstRetLtMismatch[ci.Name] = true
							}
						}
					}
				}
			}
		case *syntax.FnItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return true
			}
			if x.Sig.Ret != nil {
				if _, isRef := r3StripParensType(x.Sig.Ret).(*syntax.RefType); isRef {
					fnReturnsRef[x.Name] = true
				}
			}
			for _, gp := range x.Sig.Generics.Params {
				for _, b := range gp.Bounds {
					if r3LastSegName(b.Trait) == "Send" {
						fnNeedsSend2[x.Name] = true
					}
				}
			}
			for _, p := range x.Sig.Params {
				if it, ok := r3StripParensType(p.Type).(*syntax.ImplTraitType); ok {
					for _, b := range it.Bounds {
						if len(b.ForLifetimes) > 0 && b.Trait != nil && len(b.Trait.Segments) > 0 {
							args := b.Trait.Segments[len(b.Trait.Segments)-1].Args
							if args != nil && args.Paren && len(args.Inputs) == 1 {
								if pt, ok := r3StripParensType(args.Inputs[0]).(*syntax.PathType); ok && len(pt.Path.Segments) > 0 {
									if pl := pt.Path.Segments[len(pt.Path.Segments)-1]; pl.Args != nil && len(pl.Args.Args) >= 2 {
										if pl.Args.Args[0].Lifetime != "" && pl.Args.Args[1].Lifetime != "" && pl.Args.Args[0].Lifetime != pl.Args.Args[1].Lifetime {
											methodTakesMixedHrtb[x.Name] = true
										}
									}
								}
							}
						}
					}
				}
			}
			if x.Sig.Async && x.Body != nil {
				outerLocals := map[string]bool{}
				for _, st := range x.Body.Stmts {
					if ls, ok := st.(*syntax.LetStmt); ok {
						if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
							outerLocals[ip.Name] = true
						}
					}
				}
				if len(outerLocals) > 0 {
					visitSyntax(x.Body, func(an any) bool {
						if aw, ok := an.(*syntax.AwaitExpr); ok {
							if ace, ok := r3UnparenExpr(aw.X).(*syntax.CallExpr); ok && len(ace.Args) >= 1 {
								if re, ok := r3UnparenExpr(ace.Args[0]).(*syntax.RefExpr); ok {
									if lpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && outerLocals[lpe.Path.Segments[0].Name] {
										asyncFnAwaitsLocalRef[x.Name] = true
										return false
									}
								}
							}
						}
						return true
					})
				}
			}
			if len(x.Sig.Generics.Params) == 1 && x.Sig.Generics.Params[0].Kind == syntax.TypeParam && len(x.Sig.Params) == 1 {
				genericSingleFn[x.Name] = true
			}
			if x.Sig.Async && len(x.Sig.Params) == 1 {
				if _, ok := r3StripParensType(x.Sig.Params[0].Type).(*syntax.RefType); ok {
					asyncRefFn[x.Name] = true
				}
			}
			// Check `fn with<T, F: FnOnce(&isize) -> T>` / `fn foo<F: Fn(&u8) -> T, T: Future>`
			tyParams := map[string]bool{}
			for _, gp := range x.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					tyParams[gp.Name] = true
				}
			}
			checkFnBounds := func(bs []syntax.Bound) {
				for _, b := range bs {
					bn := r3LastSegName(b.Trait)
					if (bn == "Fn" || bn == "FnMut" || bn == "FnOnce") && b.Trait != nil && len(b.Trait.Segments) > 0 {
						args := b.Trait.Segments[len(b.Trait.Segments)-1].Args
						if args != nil && args.Paren && args.Output != nil {
							hasElidedRefIn := false
							for _, in := range args.Inputs {
								if rt, ok := r3StripParensType(in).(*syntax.RefType); ok && (rt.Lifetime == "" || rt.Lifetime == "'_") {
									hasElidedRefIn = true
								}
							}
							if hasElidedRefIn {
								if opt, ok := r3StripParensType(args.Output).(*syntax.PathType); ok && len(opt.Path.Segments) == 1 && tyParams[opt.Path.Segments[0].Name] {
									hrtbFnGenericRet[x.Name] = true
								}
							}
						}
					}
					if len(b.ForLifetimes) > 0 && b.Trait != nil {
						tr := r3LastSegName(b.Trait)
						if tr != "Fn" && tr != "FnMut" && tr != "FnOnce" {
							fnTakesHrtbTrait[x.Name] = tr
						}
					}
				}
			}
			for _, gp := range x.Sig.Generics.Params {
				checkFnBounds(gp.Bounds)
			}
			for _, wp := range x.Sig.Generics.Where {
				checkFnBounds(wp.Bounds)
			}
			// Check `fn foo<'a>(x: &'a u32) -> &'a u32`
			if len(x.Sig.Params) == 1 && x.Sig.Ret != nil {
				r0, ok0 := r3StripParensType(x.Sig.Params[0].Type).(*syntax.RefType)
				rr, ok1 := r3StripParensType(x.Sig.Ret).(*syntax.RefType)
				if ok0 && ok1 && r0.Lifetime != "" && r0.Lifetime == rr.Lifetime {
					fnRetRefSameAsArg[x.Name] = true
				}
			}
			// Check implied nested-ref bounds `&'a &'b ()` in params or return type
			ltIdx := map[string]int{}
			li := 0
			for _, gp := range x.Sig.Generics.Params {
				if gp.Kind == syntax.LifetimeParam {
					ltIdx[gp.Name] = li
					li++
				}
			}
			if li >= 2 {
				scanNested := func(t syntax.Type) {
					visitSyntax(t, func(tn any) bool {
						if rt, ok := tn.(*syntax.RefType); ok && rt.Lifetime != "" {
							if inner, ok := r3StripParensType(rt.Elem).(*syntax.RefType); ok && inner.Lifetime != "" && inner.Lifetime != rt.Lifetime {
								ia, okA := ltIdx[rt.Lifetime]
								ib, okB := ltIdx[inner.Lifetime]
								if okA && okB {
									fnImpliedBounds[x.Name] = append(fnImpliedBounds[x.Name], [2]int{ia, ib}) // ib must outlive ia
								}
							}
						}
						return true
					})
				}
				for _, p := range x.Sig.Params {
					scanNested(p.Type)
				}
				scanNested(x.Sig.Ret)
			}
			// Check `fn foo<'b, 'a>() -> PhantomData<&'b &'a ()>` (or tuple containing it)
			if x.Sig.Ret != nil {
				visitSyntax(x.Sig.Ret, func(tn any) bool {
					if pt, ok := tn.(*syntax.PathType); ok && r3LastSegName(pt.Path) == "PhantomData" {
						last := pt.Path.Segments[len(pt.Path.Segments)-1]
						if last.Args != nil && len(last.Args.Args) == 1 {
							if rt, ok := r3StripParensType(last.Args.Args[0].Type).(*syntax.RefType); ok && rt.Lifetime != "" {
								if inner, ok := r3StripParensType(rt.Elem).(*syntax.RefType); ok && inner.Lifetime != "" && inner.Lifetime != rt.Lifetime {
									fnReturnsPhantomNestedRef[x.Name] = true
								}
							}
						}
					}
					return true
				})
			}
		}
		return true
	})
	_ = fnAssociatedConstStatic

	// Identify traits whose sole impl is for a `'static` type (e.g. `impl Y for A<'static>`, `impl Trait for &'static ()`, `impl Copy for Foo<'static>`)
	for tr, ims := range traitImpls {
		if len(ims) != 1 {
			continue
		}
		im := ims[0]
		if tr == "Copy" {
			if pt, ok := r3StripParensType(im.SelfTy).(*syntax.PathType); ok && len(pt.Path.Segments) > 0 {
				last := pt.Path.Segments[len(pt.Path.Segments)-1]
				if last.Args != nil {
					for _, ga := range last.Args.Args {
						if ga.Lifetime == "'static" {
							staticOnlyCopyStruct[last.Name] = true
						}
					}
				}
			}
			continue
		}
		switch st := r3StripParensType(im.SelfTy).(type) {
		case *syntax.RefType:
			if st.Lifetime == "'static" {
				staticOnlyTraitImpl[tr] = "&'static"
			}
		case *syntax.PathType:
			if len(st.Path.Segments) > 0 {
				last := st.Path.Segments[len(st.Path.Segments)-1]
				if last.Args != nil {
					for _, ga := range last.Args.Args {
						if ga.Lifetime == "'static" {
							staticOnlyTraitImpl[tr] = last.Name
						}
					}
				}
			}
		}
	}

	// ---- Rule A: Static/const struct init with generic fn `&id` coerced to `&dyn for<'a, ...> Fn(...)` ----
	ck.r3WalkExpanded(f, func(n any) bool {
		se, ok := n.(*syntax.StructExpr)
		if !ok {
			return true
		}
		st := idx.structs[r3LastSegName(se.Path)]
		if st == nil {
			return true
		}
		hrtbFnFields := map[string]bool{}
		for _, fld := range st.Fields {
			if rt, ok := r3StripParensType(fld.Type).(*syntax.RefType); ok {
				if dt, ok := r3StripParensType(rt.Elem).(*syntax.DynTraitType); ok {
					for _, b := range dt.Bounds {
						if len(b.ForLifetimes) > 0 && (r3LastSegName(b.Trait) == "Fn" || r3LastSegName(b.Trait) == "FnMut" || r3LastSegName(b.Trait) == "FnOnce") {
							hrtbFnFields[fld.Name] = true
						}
					}
				}
			}
		}
		for _, fi := range se.Fields {
			if !hrtbFnFields[fi.Name] {
				continue
			}
			val := r3UnparenExpr(fi.Value)
			if re, ok := val.(*syntax.RefExpr); ok {
				val = r3UnparenExpr(re.X)
			}
			if pe, ok := val.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && genericSingleFn[pe.Path.Segments[0].Name] {
				ck.errorf(fi.Value.ExprPos(), "", "implementation of `Fn` is not general enough")
			}
		}
		return true
	})

	// ---- Rule B: Struct `Foo(Box<dyn for<'a> NonFnTrait<&'a T>>)` initialized with `Box::new(|_| ())` ----
	boxDynHrtbNonFnStructs := map[string]bool{}
	ck.r3WalkExpanded(f, func(n any) bool {
		st, ok := n.(*syntax.StructItem)
		if !ok || !ck.in.cfgAttrs(st.Attrs) {
			return true
		}
		for _, fld := range st.Fields {
			if pt, ok := r3StripParensType(fld.Type).(*syntax.PathType); ok && r3LastSegName(pt.Path) == "Box" {
				last := pt.Path.Segments[len(pt.Path.Segments)-1]
				if last.Args != nil && len(last.Args.Args) == 1 {
					if dt, ok := r3StripParensType(last.Args.Args[0].Type).(*syntax.DynTraitType); ok {
						for _, b := range dt.Bounds {
							bn := r3LastSegName(b.Trait)
							if len(b.ForLifetimes) > 0 && bn != "Fn" && bn != "FnMut" && bn != "FnOnce" {
								boxDynHrtbNonFnStructs[st.Name] = true
							}
						}
					}
				}
			}
		}
		return true
	})
	if len(boxDynHrtbNonFnStructs) > 0 {
		ck.r3WalkExpanded(f, func(n any) bool {
			ce, ok := n.(*syntax.CallExpr)
			if !ok || len(ce.Args) != 1 {
				return true
			}
			pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || !boxDynHrtbNonFnStructs[r3LastSegName(pe.Path)] {
				return true
			}
			if bce, ok := r3UnparenExpr(ce.Args[0]).(*syntax.CallExpr); ok && len(bce.Args) == 1 {
				if bpe, ok := r3UnparenExpr(bce.Fn).(*syntax.PathExpr); ok && r3LastSegName(bpe.Path) == "new" {
					if cl, ok := r3UnparenExpr(bce.Args[0]).(*syntax.ClosureExpr); ok {
						// Unannotated closure parameter passed to `dyn for<'a> NonFnTrait<&'a T>`
						allUnannot := len(cl.Params) > 0
						for _, cp := range cl.Params {
							if cp.Type != nil {
								allUnannot = false
							}
						}
						if allUnannot {
							ck.errorf(cl.Pos, "", "implementation of `FnOnce` is not general enough")
						}
					}
				}
			}
			return true
		})
	}

	// ---- Rule C: Per-function lifetime / HRTB / type-outlives checks ----
	var walkFn func(fn *syntax.FnItem, implGen *syntax.Generics, implSelfName string, traitItem *syntax.TraitItem)
	walkFn = func(fn *syntax.FnItem, implGen *syntax.Generics, implSelfName string, traitItem *syntax.TraitItem) {
		if fn == nil || fn.Body == nil || !ck.in.cfgAttrs(fn.Attrs) {
			return
		}
		var gs []*syntax.Generics
		if implGen != nil {
			gs = append(gs, implGen)
		}
		if traitItem != nil {
			gs = append(gs, &traitItem.Generics)
		}
		gs = append(gs, &fn.Sig.Generics)
		env := newR3LtEnv(gs...)
		for _, p := range fn.Sig.Params {
			env.addImpliedFromType(p.Type)
		}

		// Map param names -> their types and ref lifetimes
		paramTy := map[string]syntax.Type{}
		paramRefLt := map[string]string{}                     // `x: &'a T` -> "'a" (or "'elided_x")
		paramMutTupleLt := map[string]string{}                // `x: &mut (&'a T,)` -> "'a"
		paramMutVecLt := map[string]string{}                  // `data: &'b mut Vec<&'b u32>` -> "'b"
		paramFnPtrLt := map[string]string{}                   // `x: fn(&'static i32)` -> "'static"
		paramFnPtrRetLt := map[string]string{}                // `f: fn(&'a u32) -> &'a u32` -> "'a"
		paramTakesFnPtrLt := map[string]string{}              // `f: impl FnOnce(fn(&'a i32))` -> "'a"
		paramAssocProjLt := map[string][2]string{}            // `x: <I as Foo<&'a isize>>::A` -> [Trait, "'a"]
		paramStructFieldsLt := map[string]map[string]string{} // `x: St<'a, 'b, T>` -> field -> "'a"
		paramBoxAssocLt := map[string]string{}                // `s: Box<<&'a T as A>::X>` -> "'a"
		paramImplHrtbGat := map[string]bool{}                 // `x: &impl for<'a> X<Y<'a> = &'a ()>` or `x: &T` with `T: for<'a> X<Y<'a> = &'a ()>`

		// Collect typarams with `for<'a> X<Y<'a> = &'a ()>`
		hrtbGatTyParams := map[string]bool{}
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				for _, b := range gp.Bounds {
					if len(b.ForLifetimes) > 0 && b.Trait != nil && len(b.Trait.Segments) > 0 {
						last := b.Trait.Segments[len(b.Trait.Segments)-1]
						if last.Args != nil {
							for _, ga := range last.Args.Args {
								if ga.AssocName != "" && ga.Type != nil {
									if rt, ok := r3StripParensType(ga.Type).(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'static" {
										hrtbGatTyParams[gp.Name] = true
									}
								}
							}
						}
					}
				}
			}
		}

		for _, p := range fn.Sig.Params {
			ip, ok := p.Pat.(*syntax.IdentPat)
			if !ok || p.Type == nil {
				continue
			}
			t := r3StripParensType(p.Type)
			paramTy[ip.Name] = t
			switch pt := t.(type) {
			case *syntax.RefType:
				lt := pt.Lifetime
				if lt == "" || lt == "'_" {
					lt = "'_param_" + ip.Name
				}
				paramRefLt[ip.Name] = lt
				if pt.Mut {
					if tt, ok := r3StripParensType(pt.Elem).(*syntax.TupleType); ok && len(tt.Elems) >= 1 {
						if ert, ok := r3StripParensType(tt.Elems[0]).(*syntax.RefType); ok && ert.Lifetime != "" {
							paramMutTupleLt[ip.Name] = ert.Lifetime
						}
					}
					if vpt, ok := r3StripParensType(pt.Elem).(*syntax.PathType); ok && r3LastSegName(vpt.Path) == "Vec" {
						last := vpt.Path.Segments[len(vpt.Path.Segments)-1]
						if last.Args != nil && len(last.Args.Args) == 1 {
							if ert, ok := r3StripParensType(last.Args.Args[0].Type).(*syntax.RefType); ok && ert.Lifetime != "" {
								paramMutVecLt[ip.Name] = ert.Lifetime
							}
						}
					}
				} else {
					if it, ok := r3StripParensType(pt.Elem).(*syntax.ImplTraitType); ok {
						for _, b := range it.Bounds {
							if len(b.ForLifetimes) > 0 {
								paramImplHrtbGat[ip.Name] = true
							}
						}
					} else if ppt, ok := r3StripParensType(pt.Elem).(*syntax.PathType); ok && len(ppt.Path.Segments) == 1 && hrtbGatTyParams[ppt.Path.Segments[0].Name] {
						paramImplHrtbGat[ip.Name] = true
					} else if tt, ok := r3StripParensType(pt.Elem).(*syntax.TupleType); ok && len(tt.Elems) == 0 {
						paramImplHrtbGat[ip.Name] = true
					}
				}
			case *syntax.FnPtrType:
				if len(pt.Params) == 1 {
					if rt, ok := r3StripParensType(pt.Params[0]).(*syntax.RefType); ok && rt.Lifetime != "" {
						paramFnPtrLt[ip.Name] = rt.Lifetime
						if rrt, ok := r3StripParensType(pt.Ret).(*syntax.RefType); ok && rrt.Lifetime == rt.Lifetime {
							paramFnPtrRetLt[ip.Name] = rt.Lifetime
						}
					}
				}
			case *syntax.ImplTraitType:
				for _, b := range pt.Bounds {
					bn := r3LastSegName(b.Trait)
					if (bn == "Fn" || bn == "FnMut" || bn == "FnOnce") && b.Trait != nil && len(b.Trait.Segments) > 0 {
						args := b.Trait.Segments[len(b.Trait.Segments)-1].Args
						if args != nil && args.Paren && len(args.Inputs) == 1 {
							if fp, ok := r3StripParensType(args.Inputs[0]).(*syntax.FnPtrType); ok && len(fp.Params) == 1 {
								if rt, ok := r3StripParensType(fp.Params[0]).(*syntax.RefType); ok && rt.Lifetime != "" {
									paramTakesFnPtrLt[ip.Name] = rt.Lifetime
								}
							}
						}
					}
				}
			case *syntax.PathType:
				if pt.Path != nil && pt.Path.QTrait != nil && len(pt.Path.QTrait.Segments) > 0 {
					tlast := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1]
					if tlast.Args != nil {
						for _, ga := range tlast.Args.Args {
							if ga.Lifetime != "" {
								paramAssocProjLt[ip.Name] = [2]string{tlast.Name, ga.Lifetime}
							} else if rt, ok := r3StripParensType(ga.Type).(*syntax.RefType); ok && rt.Lifetime != "" {
								paramAssocProjLt[ip.Name] = [2]string{tlast.Name, rt.Lifetime}
							}
						}
					}
				}
				if r3LastSegName(pt.Path) == "Box" && len(pt.Path.Segments) > 0 {
					last := pt.Path.Segments[len(pt.Path.Segments)-1]
					if last.Args != nil && len(last.Args.Args) == 1 {
						if inner, ok := r3StripParensType(last.Args.Args[0].Type).(*syntax.PathType); ok && inner.Path != nil && inner.Path.QSelf != nil {
							if rt, ok := r3StripParensType(inner.Path.QSelf).(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'static" {
								paramBoxAssocLt[ip.Name] = rt.Lifetime
							}
						}
					}
				}
				// Struct param `x: St<'a, 'b, T>` -> map field -> substituted lifetime
				if st := idx.structs[r3LastSegName(pt.Path)]; st != nil && len(pt.Path.Segments) > 0 {
					last := pt.Path.Segments[len(pt.Path.Segments)-1]
					if last.Args != nil {
						ltSub := map[string]string{}
						li := 0
						for _, gp := range st.Generics.Params {
							if gp.Kind == syntax.LifetimeParam {
								for li < len(last.Args.Args) && last.Args.Args[li].Lifetime == "" {
									li++
								}
								if li < len(last.Args.Args) {
									ltSub[gp.Name] = last.Args.Args[li].Lifetime
									li++
								}
							}
						}
						if len(ltSub) > 0 {
							fmap := map[string]string{}
							for _, fld := range st.Fields {
								if rt, ok := r3StripParensType(fld.Type).(*syntax.RefType); ok && ltSub[rt.Lifetime] != "" {
									fmap[fld.Name] = ltSub[rt.Lifetime]
								}
							}
							if len(fmap) > 0 {
								paramStructFieldsLt[ip.Name] = fmap
							}
						}
					}
				}
			}
		}

		// C1. Type-outlives: `for<'a>` GAT/reflexive bound requiring `T: 'a` without `T: 'static`!
		//   - `for<'a> T: Get<Value<'a> = ()>` (captured in closure)
		//   - `for<'a> &'a S: 'a` (captured in closure or recursive call)
		//   - `for<'a> fn(<() as Foo<T>>::Type<'a>, &'a T)` in body
		//   - `require_trait(wrap)` where `impl<T: Project> ProjectedMyTrait for T where for<'a> T::Projected<'a>: MyTrait`
		unboundedHrtbTyParams := map[string]bool{}
		for _, wp := range fn.Sig.Generics.Where {
			if len(wp.ForLifetimes) == 0 {
				continue
			}
			forSet := map[string]bool{}
			for _, lt := range wp.ForLifetimes {
				forSet[lt] = true
			}
			// `for<'a> &'a S: 'a` (require an actual lifetime outlives bound, not a trait bound like `for<'r> &'r mut T: BufMut`!)
			if rt, ok := r3StripParensType(wp.Type).(*syntax.RefType); ok && forSet[rt.Lifetime] {
				hasForLtBound := false
				for _, b := range wp.Bounds {
					if b.Lifetime != "" && forSet[b.Lifetime] {
						hasForLtBound = true
					}
				}
				if hasForLtBound {
					if pt, ok := r3StripParensType(rt.Elem).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
						tp := pt.Path.Segments[0].Name
						if !env.tyStatic[tp] {
							unboundedHrtbTyParams[tp] = true
						}
					}
				}
			}
			// `for<'a> T: Get<Value<'a> = ()>` where `gatOutlivesSelf["Get::Value"]`
			if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 {
				tp := pt.Path.Segments[0].Name
				if !env.tyStatic[tp] {
					for _, b := range wp.Bounds {
						if b.Trait != nil && len(b.Trait.Segments) > 0 {
							tr := r3LastSegName(b.Trait)
							last := b.Trait.Segments[len(b.Trait.Segments)-1]
							if last.Args != nil {
								for _, ga := range last.Args.Args {
									if ga.AssocName != "" && gatOutlivesSelf[tr+"::"+ga.AssocName] {
										unboundedHrtbTyParams[tp] = true
									}
								}
							}
						}
					}
				}
			}
		}
		if len(unboundedHrtbTyParams) > 0 {
			// Fires if there is a closure capturing a param of type T, or a recursive call `fn::<T>()`!
			visitSyntax(fn.Body, func(bn any) bool {
				switch x := bn.(type) {
				case *syntax.ClosureExpr:
					ck.errorf(x.Pos, "", "type parameter does not live long enough")
					return false
				case *syntax.CallExpr:
					if pe, ok := r3UnparenExpr(x.Fn).(*syntax.PathExpr); ok && r3LastSegName(pe.Path) == fn.Name {
						ck.errorf(x.Pos, "", "type parameter does not live long enough")
						return false
					}
				}
				return true
			})
		}
		// `let _: for<'a> fn(<() as Foo<T>>::Type<'a>, &'a T) = ...;`
		visitSyntax(fn.Body, func(bn any) bool {
			fp, ok := bn.(*syntax.FnPtrType)
			if !ok || len(fp.ForLifetimes) == 0 {
				return true
			}
			forSet := map[string]bool{}
			for _, lt := range fp.ForLifetimes {
				forSet[lt] = true
			}
			for _, p := range fp.Params {
				if pt, ok := r3StripParensType(p).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QTrait != nil && len(pt.Path.Segments) > 0 {
					tr := r3LastSegName(pt.Path.QTrait)
					assoc := pt.Path.Segments[len(pt.Path.Segments)-1].Name
					if gatOutlivesTraitParam[tr+"::"+assoc] {
						// Check if trait generic arg is a non-`'static` type param T!
						tlast := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1]
						if tlast.Args != nil {
							for _, ga := range tlast.Args.Args {
								if tpt, ok := r3StripParensType(ga.Type).(*syntax.PathType); ok && len(tpt.Path.Segments) == 1 && !env.tyStatic[tpt.Path.Segments[0].Name] {
									ck.errorf(fp.Pos, "", "`%s` does not live long enough", tpt.Path.Segments[0].Name)
								}
							}
						}
					}
				}
			}
			return true
		})
		// `lifetimes__issue-105507.rs`: `impl<T: Project> ProjectedMyTrait for T where for<'a> T::Projected<'a>: MyTrait {}`
		// called with `Wrapper<'_, Option<T>>` where `T` lacks `T: 'static`!
		if hasHrtbGatImpl && len(gatOutlivesSelf) > 0 {
			for pname, pt := range paramTy {
				// `wrap: Wrapper<'_, Option<T>>` where `T` is a non-'static typaram
				var foundTp string
				visitSyntax(pt, func(tn any) bool {
					if p, ok := tn.(*syntax.PathType); ok && len(p.Path.Segments) == 1 {
						for _, gp := range fn.Sig.Generics.Params {
							if gp.Kind == syntax.TypeParam && gp.Name == p.Path.Segments[0].Name && !env.tyStatic[gp.Name] {
								foundTp = gp.Name
							}
						}
					}
					return true
				})
				if foundTp != "" {
					visitSyntax(fn.Body, func(bn any) bool {
						if ce, ok := bn.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
							if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && ape.Path.Segments[0].Name == pname {
								ck.errorf(ce.Pos, "", "`%s` does not live long enough", foundTp)
							}
						}
						return true
					})
				}
			}
		}

		// C2. Fn-ptr contravariance: `f(x)` where `f: impl FnOnce(fn(&'a i32))` and `x: fn(&'static i32)`!
		if len(paramTakesFnPtrLt) > 0 && len(paramFnPtrLt) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				ce, ok := bn.(*syntax.CallExpr)
				if !ok || len(ce.Args) != 1 {
					return true
				}
				fpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
				if !ok || fpe.Path == nil || len(fpe.Path.Segments) != 1 {
					return true
				}
				expectedLt := paramTakesFnPtrLt[fpe.Path.Segments[0].Name]
				if expectedLt == "" {
					return true
				}
				ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr)
				if !ok || ape.Path == nil || len(ape.Path.Segments) != 1 {
					return true
				}
				actualLt := paramFnPtrLt[ape.Path.Segments[0].Name]
				// Contravariant: `fn(&actualLt)` <: `fn(&expectedLt)` requires `expectedLt: actualLt`!
				if actualLt != "" && !env.proves(expectedLt, actualLt) {
					ck.errorf(ce.Pos, "", "lifetime may not live long enough")
				}
				return true
			})
		}

		// C3. `let _: fn(&()) = |_: &'a ()| {};` (HRTB fn ptr from closure with specific named lifetime)
		visitSyntax(fn.Body, func(bn any) bool {
			ls, ok := bn.(*syntax.LetStmt)
			if !ok || ls.Type == nil || ls.Init == nil {
				return true
			}
			fp, ok := r3StripParensType(ls.Type).(*syntax.FnPtrType)
			if !ok {
				return true
			}
			// (a) `let _: fn(&()) = |_: &'a ()| {};`
			if cl, ok := r3UnparenExpr(ls.Init).(*syntax.ClosureExpr); ok {
				if len(fp.Params) == 1 && len(cl.Params) == 1 {
					if frt, ok := r3StripParensType(fp.Params[0]).(*syntax.RefType); ok && (frt.Lifetime == "" || frt.Lifetime == "'_") {
						if crt, ok := r3StripParensType(cl.Params[0].Type).(*syntax.RefType); ok && crt.Lifetime != "" && crt.Lifetime != "'_" && crt.Lifetime != "'static" {
							ck.errorf(cl.Pos, "", "lifetime may not live long enough")
						}
					}
				}
				// (b) `fn bar<'a, 'b>() -> fn(&'a u32, &'b u32) -> &'a u32 { let g: fn(_, _) -> _ = |_x, y| y; g }`
				if fn.Sig.Ret != nil {
					if rfp, ok := r3StripParensType(fn.Sig.Ret).(*syntax.FnPtrType); ok && len(rfp.Params) == 2 && len(cl.Params) == 2 && rfp.Ret != nil {
						r0, ok0 := r3StripParensType(rfp.Params[0]).(*syntax.RefType)
						r1, ok1 := r3StripParensType(rfp.Params[1]).(*syntax.RefType)
						rr, ok2 := r3StripParensType(rfp.Ret).(*syntax.RefType)
						if ok0 && ok1 && ok2 {
							if bpe, ok := r3UnparenExpr(cl.Body).(*syntax.PathExpr); ok && bpe.Path != nil && len(bpe.Path.Segments) == 1 {
								retVar := bpe.Path.Segments[0].Name
								if ip1, ok := cl.Params[1].Pat.(*syntax.IdentPat); ok && ip1.Name == retVar {
									if !env.proves(r1.Lifetime, rr.Lifetime) {
										ck.errorf(cl.Pos, "", "lifetime may not live long enough")
									}
								} else if ip0, ok := cl.Params[0].Pat.(*syntax.IdentPat); ok && ip0.Name == retVar {
									if !env.proves(r0.Lifetime, rr.Lifetime) {
										ck.errorf(cl.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
					}
				}
			}
			// (c) `let f: fn(_, &'a T) -> &'static T = foo;` where `foo` has implied bound `'b: 'a`!
			if pe, ok := r3UnparenExpr(ls.Init).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				callee := pe.Path.Segments[0].Name
				if len(fnImpliedBounds[callee]) > 0 && len(fp.Params) == 2 && fp.Ret != nil {
					if rIn, ok0 := r3StripParensType(fp.Params[1]).(*syntax.RefType); ok0 {
						if rOut, ok1 := r3StripParensType(fp.Ret).(*syntax.RefType); ok1 && !env.proves(rIn.Lifetime, rOut.Lifetime) {
							ck.errorf(ls.Pos, "", "lifetime may not live long enough")
						}
					}
				}
			}
			return true
		})

		// C4. Reify / UnsafeFnPointer cast returning `&'static T` from `x: &'a T`:
		//   `let f: fn(_) -> _ = foo; f(x)` / `let g: unsafe fn(_) -> _ = f; unsafe { g(input) }`
		if fn.Sig.Ret != nil {
			if retRt, ok := r3StripParensType(fn.Sig.Ret).(*syntax.RefType); ok && retRt.Lifetime != "" {
				reifiedIdFn := map[string]bool{}
				visitSyntax(fn.Body, func(bn any) bool {
					if ls, ok := bn.(*syntax.LetStmt); ok && ls.Init != nil && ls.Type != nil {
						if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
							if _, isFp := r3StripParensType(ls.Type).(*syntax.FnPtrType); isFp {
								if pe, ok := r3UnparenExpr(ls.Init).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
									nm := pe.Path.Segments[0].Name
									if fnRetRefSameAsArg[nm] || paramFnPtrRetLt[nm] != "" {
										reifiedIdFn[ip.Name] = true
									}
								}
							}
						}
					}
					return true
				})
				if len(reifiedIdFn) > 0 {
					visitSyntax(fn.Body, func(bn any) bool {
						if ce, ok := bn.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
							if fpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && fpe.Path != nil && len(fpe.Path.Segments) == 1 && reifiedIdFn[fpe.Path.Segments[0].Name] {
								if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
									if argLt := paramRefLt[ape.Path.Segments[0].Name]; argLt != "" && !env.proves(argLt, retRt.Lifetime) {
										ck.errorf(ce.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
						return true
					})
				}
				// Also `(extend_inner as fn(_) -> _)(x)` where `extend_inner` has implied nested-ref bound!
				visitSyntax(fn.Body, func(bn any) bool {
					ce, ok := bn.(*syntax.CallExpr)
					if !ok || len(ce.Args) == 1 {
						if ce != nil && len(ce.Args) == 1 {
							if cast, ok := r3UnparenExpr(ce.Fn).(*syntax.CastExpr); ok {
								if pe, ok := r3UnparenExpr(cast.X).(*syntax.PathExpr); ok && len(fnImpliedBounds[r3LastSegName(pe.Path)]) > 0 {
									if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
										if argLt := paramRefLt[ape.Path.Segments[0].Name]; argLt != "" && !env.proves(argLt, retRt.Lifetime) {
											ck.errorf(ce.Pos, "", "lifetime may not live long enough")
										}
									}
								}
							}
						}
					}
					return true
				})
				// Also `<()>::EVIL(b)` / `<IndirectEvil>::EVIL(b)` / `<Evil>::INHERENT_EVIL(b)` where const has `fn(&'b u32) -> &'a u32`!
				if len(assocConstRetLtMismatch) > 0 {
					visitSyntax(fn.Body, func(bn any) bool {
						if ce, ok := bn.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
							if pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && assocConstRetLtMismatch[r3LastSegName(pe.Path)] {
								if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
									if argLt := paramRefLt[ape.Path.Segments[0].Name]; argLt != "" && !env.proves(argLt, retRt.Lifetime) {
										ck.errorf(ce.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
						return true
					})
				}
				// Also `let f = foo; f.baz(x)` where `foo` returns `PhantomData<&'b &'a ()>` (implied `'a: 'b` not satisfied by caller!)
				if len(fnReturnsPhantomNestedRef) > 0 {
					phantomFnVars := map[string]bool{}
					visitSyntax(fn.Body, func(bn any) bool {
						if ls, ok := bn.(*syntax.LetStmt); ok && ls.Init != nil {
							if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
								if pe, ok := r3UnparenExpr(ls.Init).(*syntax.PathExpr); ok && fnReturnsPhantomNestedRef[r3LastSegName(pe.Path)] {
									phantomFnVars[ip.Name] = true
								}
							}
						}
						return true
					})
					if len(phantomFnVars) > 0 {
						visitSyntax(fn.Body, func(bn any) bool {
							if mc, ok := bn.(*syntax.MethodCallExpr); ok && len(mc.Args) == 1 {
								if rpe, ok := r3UnparenExpr(mc.Recv).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && phantomFnVars[rpe.Path.Segments[0].Name] {
									if ape, ok := r3UnparenExpr(mc.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
										if argLt := paramRefLt[ape.Path.Segments[0].Name]; argLt != "" && !env.proves(argLt, retRt.Lifetime) {
											ck.errorf(mc.Pos, "", "lifetime may not live long enough")
										}
									}
								}
							}
							return true
						})
					}
				}
				// Also `<() as Foo<'a>>::C` returned as `&'static u32`!
				if retRt.Lifetime == "'static" {
					visitSyntax(fn.Body, func(bn any) bool {
						if pe, ok := bn.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QTrait != nil && len(pe.Path.QTrait.Segments) > 0 {
							tlast := pe.Path.QTrait.Segments[len(pe.Path.QTrait.Segments)-1]
							if tlast.Args != nil {
								for _, ga := range tlast.Args.Args {
									if ga.Lifetime != "" && !env.proves(ga.Lifetime, "'static") {
										ck.errorf(pe.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
						return true
					})
				}
				// Also `x.m()` returning `Self::Y<'_>` (when `x` is `&impl for<'a> X<Y<'a> = &'a ()>` or `&T` or `&()`) returned as `&'static ()`!
				if retRt.Lifetime == "'static" && len(traitGatRetSelfRef) > 0 {
					visitSyntax(fn.Body, func(bn any) bool {
						if mc, ok := bn.(*syntax.MethodCallExpr); ok && traitGatRetSelfRef[mc.Method] {
							if rpe, ok := r3UnparenExpr(mc.Recv).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && paramImplHrtbGat[rpe.Path.Segments[0].Name] {
								if lt := paramRefLt[rpe.Path.Segments[0].Name]; lt != "" && !env.proves(lt, "'static") {
									ck.errorf(mc.Pos, "", "lifetime may not live long enough")
								}
							}
						}
						return true
					})
				}
				// Also `let t = into_impl(x); helper(|_| t)` returning `&'static str` from `x: &'a str`!
				if retRt.Lifetime == "'static" {
					derivedFromNonStatic := map[string]bool{}
					for pname, lt := range paramRefLt {
						if !env.proves(lt, "'static") {
							derivedFromNonStatic[pname] = true
						}
					}
					visitSyntax(fn.Body, func(bn any) bool {
						if ls, ok := bn.(*syntax.LetStmt); ok && ls.Init != nil {
							if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
								if ce, ok := r3UnparenExpr(ls.Init).(*syntax.CallExpr); ok && len(ce.Args) == 1 {
									if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && derivedFromNonStatic[ape.Path.Segments[0].Name] {
										derivedFromNonStatic[ip.Name] = true
									}
								}
							}
						}
						return true
					})
					// Check tail call `helper(|_| t)` returning `&'static str`
					if len(fn.Body.Stmts) > 0 {
						if es, ok := fn.Body.Stmts[len(fn.Body.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
							if ce, ok := r3UnparenExpr(es.Expr).(*syntax.CallExpr); ok && len(ce.Args) == 1 {
								if cl, ok := r3UnparenExpr(ce.Args[0]).(*syntax.ClosureExpr); ok {
									if bpe, ok := r3UnparenExpr(cl.Body).(*syntax.PathExpr); ok && bpe.Path != nil && len(bpe.Path.Segments) == 1 && derivedFromNonStatic[bpe.Path.Segments[0].Name] {
										ck.errorf(ce.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
					}
				}
			}
		}

		// C5. Fn-item lifetime coercion mismatch (`foo::<&'a ()>` vs `foo::<&'b ()>` in assign/match/call)
		fnItemLt := map[string]string{}
		extractFnItemRefLt := func(e syntax.Expr) string {
			pe, ok := r3UnparenExpr(e).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return ""
			}
			last := pe.Path.Segments[len(pe.Path.Segments)-1]
			if last.Args != nil && len(last.Args.Args) == 1 {
				if rt, ok := r3StripParensType(last.Args.Args[0].Type).(*syntax.RefType); ok && rt.Lifetime != "" {
					return rt.Lifetime
				}
			}
			return ""
		}
		for _, st := range fn.Body.Stmts {
			switch s := st.(type) {
			case *syntax.LetStmt:
				if s.Init != nil {
					if ip, ok := s.Pat.(*syntax.IdentPat); ok {
						if lt := extractFnItemRefLt(s.Init); lt != "" {
							fnItemLt[ip.Name] = lt
						}
						if me, ok := r3UnparenExpr(s.Init).(*syntax.MatchExpr); ok && len(me.Arms) >= 2 {
							l0 := extractFnItemRefLt(me.Arms[0].Body)
							l1 := extractFnItemRefLt(me.Arms[1].Body)
							if l0 != "" && l1 != "" && l0 != l1 && (!env.proves(l0, l1) || !env.proves(l1, l0)) {
								ck.errorf(me.Arms[1].Body.ExprPos(), "", "lifetime may not live long enough")
							}
						}
					}
					// `let _: &'c () = x(a);` where `x = foo::<&'c ()>` and `a: &'a ()` with `'a` not outliving `'c`!
					if s.Type != nil {
						if ce, ok := r3UnparenExpr(s.Init).(*syntax.CallExpr); ok && len(ce.Args) == 1 {
							if fpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && fpe.Path != nil && len(fpe.Path.Segments) == 1 {
								if xlt := fnItemLt[fpe.Path.Segments[0].Name]; xlt != "" {
									if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
										if alt := paramRefLt[ape.Path.Segments[0].Name]; alt != "" && !env.proves(alt, xlt) {
											ck.errorf(ce.Pos, "", "lifetime may not live long enough")
										}
									}
								}
							}
						}
					}
				}
			case *syntax.ExprStmt:
				if ae, ok := r3UnparenExpr(s.Expr).(*syntax.AssignExpr); ok && ae.Op == "=" {
					if lpe, ok := r3UnparenExpr(ae.L).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 {
						if prevLt := fnItemLt[lpe.Path.Segments[0].Name]; prevLt != "" {
							if newLt := extractFnItemRefLt(ae.R); newLt != "" && newLt != prevLt && (!env.proves(newLt, prevLt) || !env.proves(prevLt, newLt)) {
								ck.errorf(ae.R.ExprPos(), "", "lifetime may not live long enough")
							}
						}
					}
				}
			}
		}

		// C6. Returning non-`'static` data into default-`'static` `Box<dyn Trait>` (including via type alias!)
		if fn.Sig.Ret != nil {
			retResolved := ncResolveAlias(r3StripParensType(fn.Sig.Ret), idx, 0)
			hasDefaultStaticBoxDyn := false
			visitSyntax(retResolved, func(tn any) bool {
				if pt, ok := tn.(*syntax.PathType); ok && r3LastSegName(pt.Path) == "Box" {
					last := pt.Path.Segments[len(pt.Path.Segments)-1]
					if last.Args != nil && len(last.Args.Args) == 1 {
						if dt, ok := r3StripParensType(last.Args.Args[0].Type).(*syntax.DynTraitType); ok {
							hasLtBound := false
							for _, b := range dt.Bounds {
								if b.Lifetime != "" && b.Lifetime != "'static" {
									hasLtBound = true
								}
							}
							if !hasLtBound {
								hasDefaultStaticBoxDyn = true
							}
						}
					}
				}
				return true
			})
			if hasDefaultStaticBoxDyn {
				// Check if fn has `&self` or `&'a self` or non-`'static` lifetime `'a` AND returns `Box::new(...)` capturing `&self` / non-`'static` local!
				hasNonStaticSelf := fn.Sig.SelfParam != nil && fn.Sig.SelfParam.Ref && !env.proves(fn.Sig.SelfParam.Lifetime, "'static")
				hasNonStaticLt := false
				for lt := range env.named {
					if !env.proves(lt, "'static") {
						hasNonStaticLt = true
					}
				}
				if hasNonStaticSelf || hasNonStaticLt {
					// Collect locals typed with non-`'static` lifetime `'a`
					nonStaticLocals := map[string]bool{}
					visitSyntax(fn.Body, func(bn any) bool {
						if ls, ok := bn.(*syntax.LetStmt); ok && ls.Type != nil {
							if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
								hasLt := false
								visitSyntax(ls.Type, func(tn any) bool {
									switch tt := tn.(type) {
									case *syntax.PathType:
										if tt.Path != nil {
											for _, seg := range tt.Path.Segments {
												if seg.Args != nil {
													for _, ga := range seg.Args.Args {
														if ga.Lifetime != "" && !env.proves(ga.Lifetime, "'static") {
															hasLt = true
														}
													}
												}
											}
										}
									case *syntax.RefType:
										if tt.Lifetime != "" && !env.proves(tt.Lifetime, "'static") {
											hasLt = true
										}
									}
									return true
								})
								if hasLt {
									nonStaticLocals[ip.Name] = true
								}
							}
						}
						return true
					})
					if len(fn.Body.Stmts) > 0 {
						if es, ok := fn.Body.Stmts[len(fn.Body.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
							visitSyntax(es.Expr, func(en any) bool {
								ce, ok := en.(*syntax.CallExpr)
								if !ok || len(ce.Args) != 1 {
									return true
								}
								pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
								if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 || pe.Path.Segments[len(pe.Path.Segments)-2].Name != "Box" || pe.Path.Segments[len(pe.Path.Segments)-1].Name != "new" {
									return true
								}
								capturesNonStatic := false
								visitSyntax(ce.Args[0], func(an any) bool {
									switch ax := an.(type) {
									case *syntax.RefExpr:
										if hasNonStaticSelf {
											visitSyntax(ax.X, func(xn any) bool {
												if xpe, ok := xn.(*syntax.PathExpr); ok && xpe.Path != nil && len(xpe.Path.Segments) == 1 && xpe.Path.Segments[0].Name == "self" {
													capturesNonStatic = true
												}
												return true
											})
										}
									case *syntax.MethodCallExpr:
										if hasNonStaticSelf && fn.Sig.SelfParam.Lifetime != "" {
											if xpe, ok := r3UnparenExpr(ax.Recv).(*syntax.PathExpr); ok && xpe.Path != nil && len(xpe.Path.Segments) == 1 && xpe.Path.Segments[0].Name == "self" {
												capturesNonStatic = true
											}
										}
										// Do not descend into temporary arguments of a method call (e.g. `self.0.with_key(&self.extract(...))`).
										return false
									case *syntax.PathExpr:
										if ax.Path != nil && len(ax.Path.Segments) == 1 && nonStaticLocals[ax.Path.Segments[0].Name] {
											capturesNonStatic = true
										}
									}
									return true
								})
								if capturesNonStatic {
									ck.errorf(ce.Pos, "", "lifetime may not live long enough")
								}
								return true
							})
						}
					}
				}
			}
		}

		// C7. `drop::<Box<dyn for<'z> FnMut(&'z isize) -> &'z isize>>(Box::new(|z| { x }))`
		visitSyntax(fn.Body, func(bn any) bool {
			ce, ok := bn.(*syntax.CallExpr)
			if !ok || len(ce.Args) != 1 {
				return true
			}
			pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
			if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
				return true
			}
			last := pe.Path.Segments[len(pe.Path.Segments)-1]
			if last.Args == nil {
				return true
			}
			hasStaticBoxHrtb := false
			for _, ga := range last.Args.Args {
				if pt, ok := r3StripParensType(ga.Type).(*syntax.PathType); ok && r3LastSegName(pt.Path) == "Box" {
					blast := pt.Path.Segments[len(pt.Path.Segments)-1]
					if blast.Args != nil && len(blast.Args.Args) == 1 {
						if dt, ok := r3StripParensType(blast.Args.Args[0].Type).(*syntax.DynTraitType); ok {
							hasLt := false
							hasHrtb := false
							for _, b := range dt.Bounds {
								if b.Lifetime != "" && b.Lifetime != "'static" {
									hasLt = true
								}
								if len(b.ForLifetimes) > 0 {
									hasHrtb = true
								}
							}
							if hasHrtb && !hasLt {
								hasStaticBoxHrtb = true
							}
						}
					}
				}
			}
			if hasStaticBoxHrtb {
				if bce, ok := r3UnparenExpr(ce.Args[0]).(*syntax.CallExpr); ok && len(bce.Args) == 1 {
					if cl, ok := r3UnparenExpr(bce.Args[0]).(*syntax.ClosureExpr); ok {
						visitSyntax(cl.Body, func(cn any) bool {
							if cpe, ok := cn.(*syntax.PathExpr); ok && cpe.Path != nil && len(cpe.Path.Segments) == 1 {
								if lt := paramRefLt[cpe.Path.Segments[0].Name]; lt != "" && !env.proves(lt, "'static") {
									ck.errorf(cpe.Pos, "", "lifetime may not live long enough")
								}
							}
							return true
						})
					}
				}
			}
			return true
		})

		// C8. Struct expecting `&'static` constructed from non-`'static` ref (directly, via `.split_at(...)`, default assoc ty, or `Self` with static assoc ty)
		nonStaticDerived := map[string]bool{}
		for pname, lt := range paramRefLt {
			if !env.proves(lt, "'static") {
				nonStaticDerived[pname] = true
			}
		}
		visitSyntax(fn.Body, func(bn any) bool {
			if ls, ok := bn.(*syntax.LetStmt); ok && ls.Init != nil {
				if mc, ok := r3UnparenExpr(ls.Init).(*syntax.MethodCallExpr); ok && (mc.Method == "split_at" || mc.Method == "as_bytes" || mc.Method == "as_str") {
					if rpe, ok := r3UnparenExpr(mc.Recv).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && nonStaticDerived[rpe.Path.Segments[0].Name] {
						visitSyntax(ls.Pat, func(pn any) bool {
							if ip, ok := pn.(*syntax.IdentPat); ok && ip.Name != "_" {
								nonStaticDerived[ip.Name] = true
							}
							return true
						})
					}
				}
			}
			return true
		})
		if len(nonStaticDerived) > 0 {
			isImplStaticSelf := implSelfName != "" && implSelfStaticAssoc[implSelfName+"::"+fn.Name]
			visitSyntax(fn.Body, func(bn any) bool {
				switch x := bn.(type) {
				case *syntax.CallExpr:
					pe, ok := r3UnparenExpr(x.Fn).(*syntax.PathExpr)
					if !ok || pe.Path == nil {
						return true
					}
					sname := r3LastSegName(pe.Path)
					if fi, ok := structHasStaticRefField[sname]; ok && fi < len(x.Args) {
						if ape, ok := r3UnparenExpr(x.Args[fi]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && nonStaticDerived[ape.Path.Segments[0].Name] {
							ck.errorf(x.Pos, "", "lifetime may not live long enough")
						}
					}
					if assocStaticDefault[sname] && len(x.Args) >= 2 {
						if ape, ok := r3UnparenExpr(x.Args[1]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && nonStaticDerived[ape.Path.Segments[0].Name] {
							ck.errorf(x.Pos, "", "lifetime may not live long enough")
						}
					}
					if isImplStaticSelf && sname == "Self" && len(x.Args) >= 1 {
						if ape, ok := r3UnparenExpr(x.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && nonStaticDerived[ape.Path.Segments[0].Name] {
							ck.errorf(x.Pos, "", "lifetime may not live long enough")
						}
					}
				case *syntax.StructExpr:
					sname := r3LastSegName(x.Path)
					if assocStaticDefault[sname] || (isImplStaticSelf && sname == "Self") {
						visitSyntax(x, func(sn any) bool {
							if ape, ok := sn.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && nonStaticDerived[ape.Path.Segments[0].Name] {
								ck.errorf(x.Pos, "", "lifetime may not live long enough")
								return false
							}
							return true
						})
					}
				}
				return true
			})
		}

		// C9. Static-only trait impls used with non-`'static` lifetime `'a`:
		//   - `None::<<&'a () as Trait>::Ty>` (`impl Trait for &'static ()`)
		//   - `A::<'a>::X` in match pattern (`impl Y for A<'static>`)
		//   - `[mk_foo::<'a>(); 100]` (`impl Copy for Foo<'static>`)
		if len(staticOnlyTraitImpl) > 0 || len(staticOnlyCopyStruct) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				switch x := bn.(type) {
				case *syntax.PathType:
					if x.Path != nil && x.Path.QTrait != nil && x.Path.QSelf != nil {
						tr := r3LastSegName(x.Path.QTrait)
						if staticOnlyTraitImpl[tr] == "&'static" {
							if rt, ok := r3StripParensType(x.Path.QSelf).(*syntax.RefType); ok && rt.Lifetime != "" && !env.proves(rt.Lifetime, "'static") {
								ck.errorf(x.Path.Pos, "", "lifetime may not live long enough")
							}
						}
					}
				case *syntax.PathExpr:
					if x.Path != nil && len(x.Path.Segments) >= 2 {
						seg0 := x.Path.Segments[len(x.Path.Segments)-2]
						if seg0.Args != nil {
							for _, sname := range staticOnlyTraitImpl {
								if sname == seg0.Name {
									for _, ga := range seg0.Args.Args {
										if ga.Lifetime != "" && !env.proves(ga.Lifetime, "'static") {
											ck.errorf(x.Path.Pos, "", "lifetime may not live long enough")
										}
									}
								}
							}
						}
					}
				case *syntax.ArrayRepeatExpr:
					if ce, ok := r3UnparenExpr(x.Elem).(*syntax.CallExpr); ok {
						if pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) > 0 {
							last := pe.Path.Segments[len(pe.Path.Segments)-1]
							if last.Args != nil {
								for _, ga := range last.Args.Args {
									if ga.Lifetime != "" && !env.proves(ga.Lifetime, "'static") && len(staticOnlyCopyStruct) > 0 {
										ck.errorf(x.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
					}
				}
				return true
			})
		}

		// C10. `*s` on `s: Box<<&'a T as A>::X>` where only `<&'static T as A>::X: Sized` is in where clause!
		if len(paramBoxAssocLt) > 0 {
			hasStaticSizedWhere := false
			for _, wp := range fn.Sig.Generics.Where {
				if pt, ok := r3StripParensType(wp.Type).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf != nil {
					if rt, ok := r3StripParensType(pt.Path.QSelf).(*syntax.RefType); ok && rt.Lifetime == "'static" {
						for _, b := range wp.Bounds {
							if r3LastSegName(b.Trait) == "Sized" {
								hasStaticSizedWhere = true
							}
						}
					}
				}
			}
			if hasStaticSizedWhere {
				visitSyntax(fn.Body, func(bn any) bool {
					if ue, ok := bn.(*syntax.UnaryExpr); ok && ue.Op == "*" {
						if pe, ok := r3UnparenExpr(ue.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && paramBoxAssocLt[pe.Path.Segments[0].Name] != "" {
							ck.errorf(ue.Pos, "", "lifetime may not live long enough")
						}
					}
					return true
				})
			}
		}

		// C11. `match x` where `x: &'static u32` matched against `<() as Foo<'a>>::C`!
		visitSyntax(fn.Body, func(bn any) bool {
			me, ok := bn.(*syntax.MatchExpr)
			if !ok {
				return true
			}
			spe, ok := r3UnparenExpr(me.X).(*syntax.PathExpr)
			if !ok || spe.Path == nil || len(spe.Path.Segments) != 1 || paramRefLt[spe.Path.Segments[0].Name] != "'static" {
				return true
			}
			for _, arm := range me.Arms {
				if pp, ok := arm.Pat.(*syntax.PathPat); ok && pp.Path != nil && pp.Path.QTrait != nil && len(pp.Path.QTrait.Segments) > 0 {
					tlast := pp.Path.QTrait.Segments[len(pp.Path.QTrait.Segments)-1]
					if tlast.Args != nil {
						for _, ga := range tlast.Args.Args {
							if ga.Lifetime != "" && !env.proves(ga.Lifetime, "'static") {
								ck.errorf(pp.Path.Pos, "", "lifetime may not live long enough")
							}
						}
					}
				}
			}
			return true
		})

		// C12. `move || use_val(&orig)` returning a reference to a local moved into the closure!
		localOwnedVars := map[string]bool{}
		visitSyntax(fn.Body, func(bn any) bool {
			if ls, ok := bn.(*syntax.LetStmt); ok {
				if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
					if ls.Type == nil {
						localOwnedVars[ip.Name] = true
					} else if _, isRef := r3StripParensType(ls.Type).(*syntax.RefType); !isRef {
						localOwnedVars[ip.Name] = true
					}
				}
			}
			return true
		})
		if len(localOwnedVars) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				cl, ok := bn.(*syntax.ClosureExpr)
				if !ok || !cl.Move {
					return true
				}
				// Tail expression of `move || ...` is `fn_returning_ref(&orig)` or `&orig`!
				body := r3UnparenExpr(cl.Body)
				if blk, ok := body.(*syntax.BlockExpr); ok && len(blk.Stmts) > 0 {
					if es, ok := blk.Stmts[len(blk.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
						body = r3UnparenExpr(es.Expr)
					}
				}
				if ce, ok := body.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
					if fpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && fnRetRefSameAsArg[r3LastSegName(fpe.Path)] {
						if re, ok := r3UnparenExpr(ce.Args[0]).(*syntax.RefExpr); ok && !re.Raw {
							if lpe, ok := r3UnparenExpr(re.X).(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 && localOwnedVars[lpe.Path.Segments[0].Name] {
								ck.errorf(ce.Pos, "", "lifetime may not live long enough")
							}
						}
					}
				}
				return true
			})
		}

		// C13. Higher-ranked closure returning reference/future derived from closure param:
		//   - `iter.max_by_key(|(_, v)| v)` / `min_by_key`
		//   - `with(|y| select(x, y))` where `with<T, F: FnOnce(&isize) -> T>`
		//   - `foo(|x| bar(x))` where `foo<F: Fn(&u8) -> T, T: Future>` and `async fn bar(_: &u8)`
		visitSyntax(fn.Body, func(bn any) bool {
			switch x := bn.(type) {
			case *syntax.MethodCallExpr:
				if (x.Method == "max_by_key" || x.Method == "min_by_key") && len(x.Args) == 1 {
					if rmc, ok := x.Recv.(*syntax.MethodCallExpr); ok {
						switch rmc.Method {
						case "iter", "iter_mut", "keys", "values", "values_mut", "lines", "split", "rsplit":
							return true
						}
					}
					if cl, ok := r3UnparenExpr(x.Args[0]).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 {
						// If closure param is tuple pattern `(_, v)` and body returns `v` directly (a reference!)
						if tp, ok := cl.Params[0].Pat.(*syntax.TuplePat); ok {
							tupVars := map[string]bool{}
							for _, ep := range tp.Elems {
								if ip, ok := ep.(*syntax.IdentPat); ok && ip.Name != "_" {
									tupVars[ip.Name] = true
								}
							}
							if bpe, ok := r3UnparenExpr(cl.Body).(*syntax.PathExpr); ok && bpe.Path != nil && len(bpe.Path.Segments) == 1 && tupVars[bpe.Path.Segments[0].Name] {
								ck.errorf(bpe.Pos, "", "lifetime may not live long enough")
							}
						}
					}
				}
			case *syntax.CallExpr:
				if fpe, ok := r3UnparenExpr(x.Fn).(*syntax.PathExpr); ok && hrtbFnGenericRet[r3LastSegName(fpe.Path)] && len(x.Args) == 1 {
					if cl, ok := r3UnparenExpr(x.Args[0]).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 {
						if ip, ok := cl.Params[0].Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
							body := r3UnparenExpr(cl.Body)
							if blk, ok := body.(*syntax.BlockExpr); ok && len(blk.Stmts) == 1 {
								if es, ok := blk.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
									body = r3UnparenExpr(es.Expr)
								}
							}
							if ice, ok := body.(*syntax.CallExpr); ok {
								if ipe, ok := r3UnparenExpr(ice.Fn).(*syntax.PathExpr); ok {
									inm := r3LastSegName(ipe.Path)
									// Either `async fn bar(x)` or fn returning reference tied to `y` (pre-indexed O(1))!
									returnsParamRef := asyncRefFn[inm] || fnReturnsRef[inm]
									if returnsParamRef {
										for _, ia := range ice.Args {
											if iape, ok := r3UnparenExpr(ia).(*syntax.PathExpr); ok && iape.Path != nil && len(iape.Path.Segments) == 1 && iape.Path.Segments[0].Name == ip.Name {
												ck.errorf(ice.Pos, "", "lifetime may not live long enough")
												break
											}
										}
									}
								}
							}
						}
					}
				}
			}
			return true
		})

		// C14. Unique-borrow / Vec push / struct field invariance lifetime mismatch:
		//   - `fn extend_lifetime<'a, 'b>(x: &mut (&'a str,), y: &'b str) { let mut c = |input| x.0 = input; c(y); }`
		//   - `impl<'b> Spooky<'b> { fn m<'a>(&'a mut self) { ... let borrow: &'a ... = ...; self.borrowed = borrow; } }`
		//   - `fn produce_err<'a, 'b: 'a>(data: &'b mut Vec<&'b u32>, value: &'a u32) { ... data.push(value); }`
		if len(paramMutTupleLt) > 0 {
			closureAssignsFieldLt := map[string]string{}
			visitSyntax(fn.Body, func(bn any) bool {
				if ls, ok := bn.(*syntax.LetStmt); ok && ls.Init != nil {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
						if cl, ok := r3UnparenExpr(ls.Init).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 {
							if cp, ok := cl.Params[0].Pat.(*syntax.IdentPat); ok {
								visitSyntax(cl.Body, func(cn any) bool {
									if ae, ok := cn.(*syntax.AssignExpr); ok && ae.Op == "=" {
										if fe, ok := r3UnparenExpr(ae.L).(*syntax.FieldExpr); ok {
											if rpe, ok := r3UnparenExpr(fe.X).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
												if targetLt := paramMutTupleLt[rpe.Path.Segments[0].Name]; targetLt != "" {
													if vpe, ok := r3UnparenExpr(ae.R).(*syntax.PathExpr); ok && vpe.Path != nil && len(vpe.Path.Segments) == 1 && vpe.Path.Segments[0].Name == cp.Name {
														closureAssignsFieldLt[ip.Name] = targetLt
													}
												}
											}
										}
									}
									return true
								})
							}
						}
					}
				}
				return true
			})
			if len(closureAssignsFieldLt) > 0 {
				visitSyntax(fn.Body, func(bn any) bool {
					if ce, ok := bn.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
						if cpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && cpe.Path != nil && len(cpe.Path.Segments) == 1 {
							if targetLt := closureAssignsFieldLt[cpe.Path.Segments[0].Name]; targetLt != "" {
								if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
									if argLt := paramRefLt[ape.Path.Segments[0].Name]; argLt != "" && !env.proves(argLt, targetLt) {
										ck.errorf(ce.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
					}
					return true
				})
			}
		}
		if len(paramMutVecLt) > 0 {
			localRefLt := map[string]string{}
			for k, v := range paramRefLt {
				localRefLt[k] = v
			}
			visitSyntax(fn.Body, func(bn any) bool {
				if ls, ok := bn.(*syntax.LetStmt); ok && ls.Type != nil {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
						if rt, ok := r3StripParensType(ls.Type).(*syntax.RefType); ok && rt.Lifetime != "" {
							localRefLt[ip.Name] = rt.Lifetime
						}
					}
				}
				return true
			})
			visitSyntax(fn.Body, func(bn any) bool {
				if mc, ok := bn.(*syntax.MethodCallExpr); ok && mc.Method == "push" && len(mc.Args) == 1 {
					if rpe, ok := r3UnparenExpr(mc.Recv).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
						if targetLt := paramMutVecLt[rpe.Path.Segments[0].Name]; targetLt != "" {
							if ape, ok := r3UnparenExpr(mc.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
								if valLt := localRefLt[ape.Path.Segments[0].Name]; valLt != "" && !env.proves(valLt, targetLt) {
									alreadyOnLine := false
									for _, er := range ck.errs {
										if er.Pos.Line == mc.Pos.Line {
											alreadyOnLine = true
											break
										}
									}
									if !alreadyOnLine {
										ck.errorf(mc.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
					}
				}
				return true
			})
		}
		// `self.field = borrow;` where `self: &'a mut Struct<'b>` and `Struct.field: &'b ...`, `borrow: &'a ...` without `'a: 'b`!
		if implSelfName != "" && fn.Sig.SelfParam != nil && fn.Sig.SelfParam.Ref && fn.Sig.SelfParam.Mut {
			if st := idx.structs[implSelfName]; st != nil {
				selfFieldLt := map[string]string{}
				for _, fld := range st.Fields {
					if rt, ok := r3StripParensType(fld.Type).(*syntax.RefType); ok && rt.Lifetime != "" && rt.Lifetime != "'static" {
						selfFieldLt[fld.Name] = rt.Lifetime
					}
				}
				if len(selfFieldLt) > 0 {
					localRefLt := map[string]string{}
					visitSyntax(fn.Body, func(bn any) bool {
						if ls, ok := bn.(*syntax.LetStmt); ok && ls.Type != nil {
							if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
								if rt, ok := r3StripParensType(ls.Type).(*syntax.RefType); ok && rt.Lifetime != "" {
									localRefLt[ip.Name] = rt.Lifetime
								}
							}
						}
						return true
					})
					visitSyntax(fn.Body, func(bn any) bool {
						if ae, ok := bn.(*syntax.AssignExpr); ok && ae.Op == "=" {
							if fe, ok := r3UnparenExpr(ae.L).(*syntax.FieldExpr); ok {
								if rpe, ok := r3UnparenExpr(fe.X).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && rpe.Path.Segments[0].Name == "self" {
									if targetLt := selfFieldLt[fe.Name]; targetLt != "" {
										if vpe, ok := r3UnparenExpr(ae.R).(*syntax.PathExpr); ok && vpe.Path != nil && len(vpe.Path.Segments) == 1 {
											if valLt := localRefLt[vpe.Path.Segments[0].Name]; valLt != "" && !env.proves(valLt, targetLt) {
												ck.errorf(ae.Pos, "", "lifetime may not live long enough")
											}
										}
									}
								}
							}
						}
						return true
					})
				}
			}
		}

		// C15. Associated type projection invariance (`<T as Trait<'a>>::Type` vs `<T as Trait<'b>>::Type`)
		// and non-implied struct field outlives (`let _: &'b T = &x.f0;` where `x.f0: &'a T`)!
		localAssocProj := map[string][2]string{}
		for k, v := range paramAssocProjLt {
			localAssocProj[k] = v
		}
		extractAssocProjLt := func(t syntax.Type) (string, string) {
			pt, ok := r3StripParensType(t).(*syntax.PathType)
			if !ok || pt.Path == nil || pt.Path.QTrait == nil || len(pt.Path.QTrait.Segments) == 0 {
				return "", ""
			}
			tlast := pt.Path.QTrait.Segments[len(pt.Path.QTrait.Segments)-1]
			if tlast.Args != nil {
				for _, ga := range tlast.Args.Args {
					if ga.Lifetime != "" {
						return tlast.Name, ga.Lifetime
					}
					if rt, ok := r3StripParensType(ga.Type).(*syntax.RefType); ok && rt.Lifetime != "" {
						return tlast.Name, rt.Lifetime
					}
				}
			}
			return "", ""
		}
		visitSyntax(fn.Body, func(bn any) bool {
			ls, ok := bn.(*syntax.LetStmt)
			if !ok {
				return true
			}
			if ls.Type != nil {
				tr, lt := extractAssocProjLt(ls.Type)
				if tr != "" && lt != "" {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
						localAssocProj[ip.Name] = [2]string{tr, lt}
					}
					if ls.Init != nil {
						if pe, ok := r3UnparenExpr(ls.Init).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
							if src, ok := localAssocProj[pe.Path.Segments[0].Name]; ok && src[0] == tr && src[1] != lt {
								// Associated type projections are INVARIANT in lifetime arguments!
								ck.errorf(ls.Pos, "", "lifetime may not live long enough")
							}
						}
					}
				}
				// `let _: &'b T = &x.f0;` where `x.f0: &'a T` and `!env.proves('a, 'b)`
				if rt, ok := r3StripParensType(ls.Type).(*syntax.RefType); ok && rt.Lifetime != "" && ls.Init != nil {
					if re, ok := r3UnparenExpr(ls.Init).(*syntax.RefExpr); ok {
						if fe, ok := r3UnparenExpr(re.X).(*syntax.FieldExpr); ok {
							if pe, ok := r3UnparenExpr(fe.X).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
								if fmap := paramStructFieldsLt[pe.Path.Segments[0].Name]; fmap != nil {
									if flt := fmap[fe.Name]; flt != "" && !env.proves(flt, rt.Lifetime) {
										ck.errorf(ls.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
					}
				}
			}
			// `let z: I::A = if cond { x } else { y };` where `x` and `y` have distinct assoc projection lifetimes!
			if ls.Init != nil {
				if ie, ok := r3UnparenExpr(ls.Init).(*syntax.IfExpr); ok && ie.Then != nil && ie.Else != nil {
					getTailVar := func(e syntax.Expr) string {
						if blk, ok := r3UnparenExpr(e).(*syntax.BlockExpr); ok && len(blk.Stmts) == 1 {
							if es, ok := blk.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
								if pe, ok := r3UnparenExpr(es.Expr).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
									return pe.Path.Segments[0].Name
								}
							}
						}
						return ""
					}
					v1, v2 := getTailVar(ie.Then), getTailVar(ie.Else)
					if s1, ok1 := localAssocProj[v1]; ok1 {
						if s2, ok2 := localAssocProj[v2]; ok2 && s1[0] == s2[0] && s1[1] != s2[1] {
							ck.errorf(ie.Pos, "", "lifetime may not live long enough")
						}
					}
				}
			}
			return true
		})

		// C16. Calling `f::<'a, 'b>(())` where `f` has implied nested-ref bound `'b: 'a` and caller lacks `'b: 'a`!
		if len(fnImpliedBounds) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				ce, ok := bn.(*syntax.CallExpr)
				if !ok {
					return true
				}
				pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
				if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
					return true
				}
				last := pe.Path.Segments[len(pe.Path.Segments)-1]
				reqs := fnImpliedBounds[last.Name]
				if len(reqs) == 0 || last.Args == nil {
					return true
				}
				var lts []string
				for _, ga := range last.Args.Args {
					if ga.Lifetime != "" {
						lts = append(lts, ga.Lifetime)
					}
				}
				for _, pair := range reqs {
					ia, ib := pair[0], pair[1]
					if ia < len(lts) && ib < len(lts) && !env.proves(lts[ib], lts[ia]) {
						ck.errorf(ce.Pos, "", "lifetime may not live long enough")
						break
					}
				}
				return true
			})
		}

		// C17. Coupled pattern type annotations constraining bindings (`PairCoupledRegions` / `PairCoupledTypes`):
		// `let ((y, _z),): (PairCoupledRegions<u32>,) = ((s, &_x),); y` returning `&'static u32`!
		if len(coupledAliases) > 0 && fn.Sig.Ret != nil {
			if retRt, ok := r3StripParensType(fn.Sig.Ret).(*syntax.RefType); ok && retRt.Lifetime == "'static" {
				coupledToNonStatic := map[string]bool{}
				visitSyntax(fn.Body, func(bn any) bool {
					ls, ok := bn.(*syntax.LetStmt)
					if !ok || ls.Type == nil || ls.Init == nil {
						return true
					}
					usesCoupled := false
					visitSyntax(ls.Type, func(tn any) bool {
						if pt, ok := tn.(*syntax.PathType); ok && coupledAliases[r3LastSegName(pt.Path)] {
							usesCoupled = true
						}
						return true
					})
					if !usesCoupled {
						return true
					}
					// Check if RHS borrows a non-`'static` param!
					hasNonStatic := false
					visitSyntax(ls.Init, func(in any) bool {
						if pe, ok := in.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
							if lt := paramRefLt[pe.Path.Segments[0].Name]; lt != "" && !env.proves(lt, "'static") {
								hasNonStatic = true
							}
						}
						return true
					})
					if hasNonStatic {
						visitSyntax(ls.Pat, func(pn any) bool {
							if ip, ok := pn.(*syntax.IdentPat); ok && ip.Name != "_" {
								coupledToNonStatic[ip.Name] = true
							}
							return true
						})
					}
					return true
				})
				if len(coupledToNonStatic) > 0 && len(fn.Body.Stmts) > 0 {
					if es, ok := fn.Body.Stmts[len(fn.Body.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
						if pe, ok := r3UnparenExpr(es.Expr).(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && coupledToNonStatic[pe.Path.Segments[0].Name] {
							ck.errorf(pe.Pos, "", "lifetime may not live long enough")
						}
					}
				}
			}
		}

		// C18. Higher-ranked brand / invariant lifetime collision:
		//   - `Brand::with(|brand| f(Self { brand: brand.lt }))` (distinct HRTB brand lifetimes!)
		//   - `Thing.enter_scope(|ctx| { SameLifetime(ctx); })` (forcing HRTB `'b` to equal outer `'a`!)
		visitSyntax(fn.Body, func(bn any) bool {
			mc, ok := bn.(*syntax.MethodCallExpr)
			if !ok || len(mc.Args) != 1 {
				return true
			}
			cl, ok := r3UnparenExpr(mc.Args[0]).(*syntax.ClosureExpr)
			if !ok || len(cl.Params) != 1 {
				return true
			}
			ip, ok := cl.Params[0].Pat.(*syntax.IdentPat)
			if !ok || ip.Name == "_" {
				return true
			}
			if methodTakesMixedHrtb[mc.Method] {
				visitSyntax(cl.Body, func(cn any) bool {
					if ce, ok := cn.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
						if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 && ape.Path.Segments[0].Name == ip.Name {
							if fpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok {
								if st := idx.structs[r3LastSegName(fpe.Path)]; st != nil && len(st.Fields) == 1 {
									if fpt, ok := r3StripParensType(st.Fields[0].Type).(*syntax.PathType); ok && len(fpt.Path.Segments) > 0 {
										if fl := fpt.Path.Segments[len(fpt.Path.Segments)-1]; fl.Args != nil && len(fl.Args.Args) >= 2 {
											if fl.Args.Args[0].Lifetime != "" && fl.Args.Args[0].Lifetime == fl.Args.Args[1].Lifetime {
												ck.errorf(ce.Pos, "", "lifetime may not live long enough")
											}
										}
									}
								}
							}
						}
					}
					return true
				})
			}
			return true
		})

		// Brand::with(|brand| f(Self { brand: brand.lt })) where Brand & Self both carry invariant `PhantomData<&'a mut &'a mut ()>`
		if implSelfName != "" {
			if st := idx.structs[implSelfName]; st != nil {
				hasInvariantBrand := false
				for _, fld := range st.Fields {
					visitSyntax(fld.Type, func(tn any) bool {
						if rt, ok := tn.(*syntax.RefType); ok && rt.Mut {
							if inner, ok := r3StripParensType(rt.Elem).(*syntax.RefType); ok && inner.Mut && rt.Lifetime != "" && rt.Lifetime == inner.Lifetime {
								hasInvariantBrand = true
							}
						}
						return true
					})
				}
				if hasInvariantBrand {
					visitSyntax(fn.Body, func(bn any) bool {
						if se, ok := bn.(*syntax.StructExpr); ok && r3LastSegName(se.Path) == "Self" {
							for _, fi := range se.Fields {
								if fe, ok := r3UnparenExpr(fi.Value).(*syntax.FieldExpr); ok {
									if rpe, ok := r3UnparenExpr(fe.X).(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 && rpe.Path.Segments[0].Name != "self" {
										ck.errorf(se.Pos, "", "lifetime may not live long enough")
									}
								}
							}
						}
						return true
					})
				}
			}
		}

		// C19. HRTB `multi(Map { i: Cloned(...), ... })` where `Cloned` only implements `Trait` for a single `'a`, not `for<'a>`!
		if len(fnTakesHrtbTrait) > 0 && len(onlySpecificLtImpl) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				ce, ok := bn.(*syntax.CallExpr)
				if !ok || len(ce.Args) != 1 {
					return true
				}
				fpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
				if !ok {
					return true
				}
				reqTr := fnTakesHrtbTrait[r3LastSegName(fpe.Path)]
				if reqTr == "" {
					return true
				}
				visitSyntax(ce.Args[0], func(an any) bool {
					if ace, ok := an.(*syntax.CallExpr); ok {
						if ape, ok := r3UnparenExpr(ace.Fn).(*syntax.PathExpr); ok && onlySpecificLtImpl[r3LastSegName(ape.Path)] == reqTr {
							ck.errorf(ce.Args[0].ExprPos(), "", "implementation of `%s` is not general enough", reqTr)
							return false
						}
					}
					return true
				})
				return true
			})
		}

		// C20. `is_send(outer())` where `async fn outer()` awaits `async fn inner<'a, T: Trait + 'a>(&x, ())` with `Trait::Assoc<'a> where Self: 'a`!
		if len(fnNeedsSend2) > 0 && len(asyncFnAwaitsLocalRef) > 0 && len(gatOutlivesSelf) > 0 {
			visitSyntax(fn.Body, func(bn any) bool {
				ce, ok := bn.(*syntax.CallExpr)
				if !ok || len(ce.Args) != 1 {
					return true
				}
				fpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
				if !ok || !fnNeedsSend2[r3LastSegName(fpe.Path)] {
					return true
				}
				ice, ok := r3UnparenExpr(ce.Args[0]).(*syntax.CallExpr)
				if !ok {
					return true
				}
				ipe, ok := r3UnparenExpr(ice.Fn).(*syntax.PathExpr)
				if !ok || !asyncFnAwaitsLocalRef[r3LastSegName(ipe.Path)] {
					return true
				}
				ck.errorf(ce.Args[0].ExprPos(), "", "implementation of `Send` is not general enough")
				return true
			})
		}

		// C20b. `D::new(move |st| f(st))` where `impl<V, F: Fn(&mut V)> Y for D<V, F>` and `f: F` has `F: Fn(&mut V)`
		// (unannotated closure param `st` cannot be inferred as higher-ranked `for<'a> Fn(&'a mut V)`!)
		if len(hrtbFnMutVWrapper) > 0 {
			fnMutVParams := map[string]bool{}
			for _, gp := range fn.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					for _, b := range gp.Bounds {
						if r3LastSegName(b.Trait) == "Fn" && b.Trait != nil && len(b.Trait.Segments) > 0 {
							args := b.Trait.Segments[len(b.Trait.Segments)-1].Args
							if args != nil && args.Paren && len(args.Inputs) == 1 {
								if rt, ok := r3StripParensType(args.Inputs[0]).(*syntax.RefType); ok && rt.Mut && rt.Lifetime == "" {
									for _, p := range fn.Sig.Params {
										if pt, ok := r3StripParensType(p.Type).(*syntax.PathType); ok && len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == gp.Name {
											if ip, ok := p.Pat.(*syntax.IdentPat); ok {
												fnMutVParams[ip.Name] = true
											}
										}
									}
								}
							}
						}
					}
				}
			}
			if len(fnMutVParams) > 0 {
				visitSyntax(fn.Body, func(bn any) bool {
					ce, ok := bn.(*syntax.CallExpr)
					if !ok || len(ce.Args) != 1 {
						return true
					}
					pe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr)
					if !ok || pe.Path == nil || len(pe.Path.Segments) < 2 || !hrtbFnMutVWrapper[pe.Path.Segments[len(pe.Path.Segments)-2].Name] {
						return true
					}
					if cl, ok := r3UnparenExpr(ce.Args[0]).(*syntax.ClosureExpr); ok && len(cl.Params) == 1 && cl.Params[0].Type == nil {
						if bce, ok := r3UnparenExpr(cl.Body).(*syntax.CallExpr); ok {
							if fpe, ok := r3UnparenExpr(bce.Fn).(*syntax.PathExpr); ok && fpe.Path != nil && len(fpe.Path.Segments) == 1 && fnMutVParams[fpe.Path.Segments[0].Name] {
								ck.errorf(cl.Pos, "", "implementation of `FnOnce` is not general enough")
							}
						}
					}
					return true
				})
			}
		}

		// C21. `hr(|_v| Bounded(PhantomData)); f(x);` where `Bounded<'b: 'static>` and `x: &'a ()`!
		if len(staticBoundedStruct) > 0 {
			hrStaticVars := map[string]bool{}
			visitSyntax(fn.Body, func(bn any) bool {
				if ls, ok := bn.(*syntax.LetStmt); ok && ls.Init != nil {
					if ip, ok := ls.Pat.(*syntax.IdentPat); ok {
						if ce, ok := r3UnparenExpr(ls.Init).(*syntax.CallExpr); ok && len(ce.Args) == 1 {
							if cl, ok := r3UnparenExpr(ce.Args[0]).(*syntax.ClosureExpr); ok {
								visitSyntax(cl.Body, func(cn any) bool {
									if bce, ok := cn.(*syntax.CallExpr); ok {
										if bpe, ok := r3UnparenExpr(bce.Fn).(*syntax.PathExpr); ok && staticBoundedStruct[r3LastSegName(bpe.Path)] {
											hrStaticVars[ip.Name] = true
										}
									}
									return true
								})
							}
						}
					}
				}
				return true
			})
			if len(hrStaticVars) > 0 {
				visitSyntax(fn.Body, func(bn any) bool {
					if ce, ok := bn.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
						if fpe, ok := r3UnparenExpr(ce.Fn).(*syntax.PathExpr); ok && fpe.Path != nil && len(fpe.Path.Segments) == 1 && hrStaticVars[fpe.Path.Segments[0].Name] {
							if ape, ok := r3UnparenExpr(ce.Args[0]).(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
								if lt := paramRefLt[ape.Path.Segments[0].Name]; lt != "" && !env.proves(lt, "'static") {
									ck.errorf(ce.Pos, "", "borrowed data escapes outside of function")
								}
							}
						}
					}
					return true
				})
			}
		}
	}

	var walkAll func(items []syntax.Item)
	walkAll = func(items []syntax.Item) {
		for _, it := range ck.r3ExpandedItems(items) {
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					walkAll(x.Items)
				}
			case *syntax.FnItem:
				walkFn(x, nil, "", nil)
			case *syntax.TraitItem:
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					if fn, ok := sub.(*syntax.FnItem); ok {
						walkFn(fn, nil, "", x)
					}
				}
			case *syntax.ImplItem:
				selfName := ""
				if pt, ok := r3StripParensType(x.SelfTy).(*syntax.PathType); ok {
					selfName = r3LastSegName(pt.Path)
				}
				for _, sub := range ck.r3ExpandedItems(x.Items) {
					if fn, ok := sub.(*syntax.FnItem); ok {
						walkFn(fn, &x.Generics, selfName, nil)
					}
				}
			}
		}
	}
	walkAll(f.Items)
}
