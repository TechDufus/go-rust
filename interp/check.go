package interp

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// Static checking: errors rustc reports at compile time, found without
// running the program. The checker walks every item and function body of
// the user crate (expanding macros as the interpreter would) and reports
// what it can prove is an error; anything it cannot decide is accepted.

// CheckError is one compile error found by the static checker.
type CheckError struct {
	Pos  syntax.Pos
	Code string // rustc error code, e.g. "E0425"
	Msg  string
}

func (e CheckError) String() string {
	return fmt.Sprintf("error[%s]: %s (at %d:%d)", e.Code, e.Msg, e.Pos.Line, e.Pos.Col)
}

// Check loads a program and checks it statically without running it. It
// prints the errors found to stderr and returns rustc's compile-failure
// exit status (1) when there are any, else 0.
func Check(file, src string, ed syntax.Edition, stderr io.Writer) int {
	runMu.Lock()
	defer runMu.Unlock()
	in := &Interp{g: newGlobal(file, ed, nil, nil, io.Discard, stderr)}
	in.g.gil.Lock()
	defer in.g.gil.Unlock()
	return in.protect(func() int {
		crate, f, code := in.loadProgram(file, src)
		if crate == nil {
			return code
		}
		errs := in.checkCrate(crate, f)
		for _, e := range errs {
			fmt.Fprintln(stderr, e)
		}
		if len(errs) > 0 {
			return 1
		}
		return 0
	})
}

type checkVar struct {
	name string
	mark uint32
}

type checker struct {
	in   *Interp
	mod  *Module
	vars []checkVar
	// generic parameter names in scope (type and const parameters).
	generics []string
	errs     []CheckError
}

// checkCrate statically checks the items of the user crate parsed as f.
func (in *Interp) checkCrate(c *Crate, f *syntax.File) []CheckError {
	ck := &checker{in: in, mod: c.Root}
	ck.items(f.Items)
	ck.imports()
	sort.SliceStable(ck.errs, func(i, j int) bool {
		a, b := ck.errs[i].Pos, ck.errs[j].Pos
		return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
	})
	return ck.errs
}

func (ck *checker) errorf(pos syntax.Pos, code, format string, args ...any) {
	ck.errs = append(ck.errs, CheckError{Pos: pos, Code: code, Msg: fmt.Sprintf(format, args...)})
}

// imports reports `use` paths into the user crate that resolve to nothing
// (E0432). Paths into std are not checked: gorust's std is incomplete.
func (ck *checker) imports() {
	in := ck.in
	for _, u := range in.g.uses {
		if strings.HasPrefix(u.path[0], "$") {
			continue
		}
		if len(u.path) == 1 {
			// `use m;` naming a textually scoped macro_rules! macro.
			if md, ok := u.mod.Crate.Root.Macros[u.path[0]]; ok && md.importPath == nil {
				continue
			}
		}
		head := &importRef{Path: u.path[:1], From: u.mod}
		if u.path[0] == "" && len(u.path) > 1 {
			head.Path = u.path[:2]
		}
		intoStd := false
		ck.guard(func() {
			switch h := in.resolveImport(head, nsType).(type) {
			case *Module:
				intoStd = h.Crate == in.g.std
			case *TypeDef:
				intoStd = h.Mod == nil || h.Mod.Crate == in.g.std
			case *TraitDef:
				intoStd = h.Mod == nil || h.Mod.Crate == in.g.std
			}
		})
		if intoStd {
			continue
		}
		ir := &importRef{Path: u.path, From: u.mod}
		found := false
		ck.guard(func() {
			if u.glob {
				found = in.resolveImport(ir, nsType) != nil
				return
			}
			found = in.resolveImport(ir, nsType) != nil || in.resolveImport(ir, nsValue) != nil ||
				in.resolveMacroDef(&MacroDef{Name: u.path[len(u.path)-1], importPath: u.path, importFrom: u.mod}) != nil
		})
		if !found {
			ck.errorf(u.pos, "E0432", "unresolved import `%s`", strings.Join(u.path, "::"))
		}
	}
}

// guard runs f, turning a compile error raised by the interpreter's
// resolver or macro expander into a reported error.
func (ck *checker) guard(f func()) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*CompileError); ok {
				ck.errorf(e.Pos, "E0000", "%s", e.Msg)
				return
			}
			panic(r)
		}
	}()
	f()
}

func (ck *checker) frame() *Frame { return &Frame{mod: ck.mod} }

// ---------------------------------------------------------------------------
// Items

func (ck *checker) items(items []syntax.Item) {
	for _, it := range items {
		ck.item(it)
	}
}

func (ck *checker) item(it syntax.Item) {
	if !ck.in.cfgAttrs(itemAttrs(it)) {
		return
	}
	// Items do not see the locals of an enclosing function.
	savedVars, savedGen := ck.vars, ck.generics
	ck.vars = nil
	defer func() { ck.vars, ck.generics = savedVars, savedGen }()
	switch it := it.(type) {
	case *syntax.FnItem:
		ck.fn(&it.Sig, it.Body)
	case *syntax.StructItem:
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.fields(it.Fields)
		})
	case *syntax.EnumItem:
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			for _, v := range it.Variants {
				if ck.in.cfgAttrs(v.Attrs) {
					ck.fields(v.Fields)
				}
			}
		})
	case *syntax.TypeAliasItem:
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.bounds(it.Bounds)
			ck.ty(it.Type)
		})
	case *syntax.ImplItem:
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.ty(it.SelfTy)
			if it.Trait != nil {
				ck.typePath(it.Trait, true)
			}
			for _, sub := range it.Items {
				ck.assocItem(sub)
			}
		})
	case *syntax.TraitItem:
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.bounds(it.Supertraits)
			for _, sub := range it.Items {
				ck.assocItem(sub)
			}
		})
	case *syntax.ConstItem:
		ck.withGenerics(&it.Generics, func() {
			ck.ty(it.Type)
			if it.Value != nil {
				ck.expr(it.Value)
			}
		})
	case *syntax.StaticItem:
		ck.ty(it.Type)
		if it.Value != nil {
			ck.expr(it.Value)
		}
	case *syntax.ExternBlockItem:
		for _, sub := range it.Items {
			if f, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(f.Attrs) {
				ck.fn(&f.Sig, nil)
			}
		}
	case *syntax.ModItem:
		if !it.Inline {
			return
		}
		child, ok := ck.mod.Types[it.Name].(*Module)
		if !ok {
			return
		}
		saved := ck.mod
		ck.mod = child
		ck.items(it.Items)
		ck.mod = saved
	case *syntax.MacroItem:
		var items []syntax.Item
		ck.guard(func() { items = ck.in.expandItemMacro(it.Mac, ck.mod) })
		ck.items(items)
	}
}

func (ck *checker) assocItem(it syntax.Item) {
	if !ck.in.cfgAttrs(itemAttrs(it)) {
		return
	}
	switch it := it.(type) {
	case *syntax.FnItem:
		saved := ck.vars
		ck.vars = nil
		ck.fn(&it.Sig, it.Body)
		ck.vars = saved
	case *syntax.ConstItem:
		ck.ty(it.Type)
		if it.Value != nil {
			ck.expr(it.Value)
		}
	case *syntax.TypeAliasItem:
		ck.withGenerics(&it.Generics, func() {
			ck.genericsDecl(&it.Generics)
			ck.bounds(it.Bounds)
			ck.ty(it.Type)
		})
	case *syntax.MacroItem:
		var items []syntax.Item
		ck.guard(func() { items = ck.in.expandItemMacro(it.Mac, ck.mod) })
		for _, sub := range items {
			ck.assocItem(sub)
		}
	}
}

func (ck *checker) withGenerics(g *syntax.Generics, f func()) {
	saved := ck.generics
	for _, p := range g.Params {
		if p.Kind != syntax.LifetimeParam {
			ck.generics = append(ck.generics, p.Name)
		}
	}
	f()
	ck.generics = saved
}

func (ck *checker) fn(sig *syntax.FnSig, body *syntax.BlockExpr) {
	ck.withGenerics(&sig.Generics, func() {
		ck.genericsDecl(&sig.Generics)
		if sig.SelfParam != nil {
			ck.ty(sig.SelfParam.Type)
		}
		for _, p := range sig.Params {
			ck.ty(p.Type)
		}
		ck.ty(sig.Ret)
	})
	if body == nil {
		return
	}
	ck.withGenerics(&sig.Generics, func() {
		mark := len(ck.vars)
		for _, p := range sig.Generics.Params {
			if p.Kind == syntax.ConstParam {
				ck.bind(p.Name, 0)
			}
		}
		if sig.SelfParam != nil {
			ck.bind("self", 0)
		}
		for _, p := range sig.Params {
			ck.pat(p.Pat)
		}
		if sig.VarArgs != nil {
			ck.pat(sig.VarArgs)
		}
		ck.expr(body)
		ck.vars = ck.vars[:mark]
	})
}

func (ck *checker) fields(fs []syntax.Field) {
	for _, f := range fs {
		if ck.in.cfgAttrs(f.Attrs) {
			ck.ty(f.Type)
		}
	}
}

// genericsDecl checks the bounds, defaults and where clauses of declared
// generic parameters (the parameters themselves are already in scope).
func (ck *checker) genericsDecl(g *syntax.Generics) {
	for _, p := range g.Params {
		ck.bounds(p.Bounds)
		ck.ty(p.Default)
		ck.ty(p.Type)
	}
	for _, w := range g.Where {
		ck.ty(w.Type)
		ck.bounds(w.Bounds)
	}
}

func (ck *checker) bounds(bs []syntax.Bound) {
	for _, b := range bs {
		if b.Trait != nil {
			ck.typePath(b.Trait, true)
		}
	}
}

// ---------------------------------------------------------------------------
// Types

var primitiveTypeNames = map[string]bool{
	"u8": true, "u16": true, "u32": true, "u64": true, "u128": true, "usize": true,
	"i8": true, "i16": true, "i32": true, "i64": true, "i128": true, "isize": true,
	"f32": true, "f64": true, "bool": true, "char": true, "str": true, "Self": true,
}

// ty checks the paths named by a type.
func (ck *checker) ty(t syntax.Type) {
	switch t := t.(type) {
	case nil:
	case *syntax.PathType:
		ck.typePath(t.Path, false)
	case *syntax.RefType:
		ck.ty(t.Elem)
	case *syntax.PtrType:
		ck.ty(t.Elem)
	case *syntax.SliceType:
		ck.ty(t.Elem)
	case *syntax.ArrayType:
		ck.ty(t.Elem)
	case *syntax.ParenType:
		ck.ty(t.Elem)
	case *syntax.TupleType:
		for _, e := range t.Elems {
			ck.ty(e)
		}
	case *syntax.FnPtrType:
		for _, p := range t.Params {
			ck.ty(p)
		}
		ck.ty(t.Ret)
	case *syntax.ImplTraitType:
		ck.bounds(t.Bounds)
	case *syntax.DynTraitType:
		ck.bounds(t.Bounds)
	}
}

// typePath checks a path in type (or trait, when trait is set) position:
// a single segment must name a type, trait, generic parameter or import.
func (ck *checker) typePath(path *syntax.Path, trait bool) {
	if path == nil {
		return
	}
	if path.QSelf != nil {
		ck.ty(path.QSelf)
		if path.QTrait != nil {
			ck.typePath(path.QTrait, true)
		}
	}
	for i := range path.Segments {
		ck.genericArgs(path.Segments[i].Args)
	}
	if path.QSelf != nil || len(path.Segments) == 0 {
		return
	}
	if len(path.Segments) > 1 || path.Global {
		ck.pathPrefix(path)
		return
	}
	name := path.Segments[0].Name
	if ck.typeNameKnown(name) {
		return
	}
	if trait {
		ck.errorf(path.Pos, "E0405", "cannot find trait `%s` in this scope", name)
	} else {
		ck.errorf(path.Pos, "E0412", "cannot find type `%s` in this scope", name)
	}
}

func (ck *checker) genericArgs(a *syntax.GenericArgs) {
	if a == nil {
		return
	}
	for _, g := range a.Args {
		ck.ty(g.Type)
		ck.genericArgs(g.AssocArgs)
		ck.bounds(g.AssocBound)
	}
	for _, t := range a.Inputs {
		ck.ty(t)
	}
	ck.ty(a.Output)
}

// typeNameKnown reports whether a single-segment type name resolves. Names
// brought in by a `use` (or a glob import from std) are accepted even when
// gorust's std lacks them; unresolved user imports are reported as E0432.
func (ck *checker) typeNameKnown(name string) bool {
	if primitiveTypeNames[name] || ck.isGeneric(name) || len(name) > 0 && name[0] == '$' {
		return true
	}
	in := ck.in
	if in.lookupName(ck.mod, name, nsType) != nil || in.lookupName(ck.mod, name, nsValue) != nil {
		return true
	}
	for scope := ck.mod; scope != nil; scope = scope.Parent {
		if _, ok := scope.Types[name].(*importRef); ok {
			return true
		}
		for _, g := range scope.Globs {
			if len(g.Path) > 0 {
				switch g.Path[0] {
				case "std", "core", "alloc", "":
					return true
				}
			}
		}
		if !scope.isBlock {
			break
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Scopes

func (ck *checker) bind(name string, mark uint32) {
	ck.vars = append(ck.vars, checkVar{name, mark})
}

func (ck *checker) hasVar(name string) bool {
	for i := len(ck.vars) - 1; i >= 0; i-- {
		if ck.vars[i].name == name {
			return true
		}
	}
	return false
}

func (ck *checker) isGeneric(name string) bool {
	for _, g := range ck.generics {
		if g == name {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Paths

// valuePath checks a path used as a value (`x`, `foo::bar`, `Some`).
func (ck *checker) valuePath(path *syntax.Path) {
	if path == nil || len(path.Segments) == 0 {
		return
	}
	for i := range path.Segments {
		ck.genericArgs(path.Segments[i].Args)
	}
	if path.QSelf != nil {
		ck.ty(path.QSelf)
		if path.QTrait != nil {
			ck.typePath(path.QTrait, true)
		}
		return
	}
	first := path.Segments[0].Name
	if len(path.Segments) == 1 && !path.Global {
		if ck.hasVar(first) || ck.isGeneric(first) {
			return
		}
		switch first {
		case "self", "Self", "super", "crate":
			return
		}
		if ck.in.lookupName(ck.mod, first, nsValue) != nil || ck.in.lookupName(ck.mod, first, nsType) != nil {
			return
		}
		ck.errorf(path.Pos, "E0425", "cannot find value `%s` in this scope", first)
		return
	}
	ck.pathPrefix(path)
}

// pathPrefix checks that the first segment of a multi-segment path names
// something (a module, type, trait, enum, crate or generic parameter).
func (ck *checker) pathPrefix(path *syntax.Path) {
	if path.Global || path.QSelf != nil {
		return
	}
	first := path.Segments[0].Name
	switch first {
	case "self", "super", "crate", "std", "core", "alloc":
		return
	}
	if ck.typeNameKnown(first) {
		return
	}
	ck.errorf(path.Pos, "E0433", "failed to resolve: use of undeclared type or module `%s`", first)
}

// ---------------------------------------------------------------------------
// Patterns

// pat binds the variables a pattern introduces and checks its paths.
func (ck *checker) pat(p syntax.Pat) {
	switch p := p.(type) {
	case *syntax.IdentPat:
		if ck.in.identIsBinding(p, ck.frame()) {
			ck.bind(p.Name, p.Mark)
		}
		if p.Sub != nil {
			ck.pat(p.Sub)
		}
	case *syntax.RefPat:
		ck.pat(p.Elem)
	case *syntax.BoxPat:
		ck.pat(p.Elem)
	case *syntax.ParenPat:
		ck.pat(p.Elem)
	case *syntax.TuplePat:
		for _, e := range p.Elems {
			ck.pat(e)
		}
	case *syntax.SlicePat:
		for _, e := range p.Elems {
			ck.pat(e)
		}
	case *syntax.TupleStructPat:
		ck.pathPrefixIfQualified(p.Path)
		for _, e := range p.Elems {
			ck.pat(e)
		}
	case *syntax.StructPat:
		ck.pathPrefixIfQualified(p.Path)
		for _, f := range p.Fields {
			ck.pat(f.Pat)
		}
	case *syntax.PathPat:
		ck.pathPrefixIfQualified(p.Path)
	case *syntax.OrPat:
		// Every alternative binds the same names.
		for i, a := range p.Alts {
			if i == 0 {
				ck.pat(a)
			} else {
				mark := len(ck.vars)
				ck.pat(a)
				ck.vars = ck.vars[:mark]
			}
		}
	case *syntax.MacroPat:
		var q syntax.Pat
		ck.guard(func() { q = ck.in.expandPatMacro(p.Mac, ck.frame()) })
		if q != nil {
			ck.pat(q)
		}
	}
}

func (ck *checker) pathPrefixIfQualified(path *syntax.Path) {
	if path != nil && len(path.Segments) > 1 {
		ck.pathPrefix(path)
	}
}

// ---------------------------------------------------------------------------
// Statements and expressions

func (ck *checker) block(b *syntax.BlockExpr) {
	saved := ck.mod
	ck.guard(func() {
		if m := ck.in.blockModule(b, ck.frame()); m != nil {
			ck.mod = m
		}
	})
	mark := len(ck.vars)
	ck.stmts(b.Stmts)
	ck.vars = ck.vars[:mark]
	ck.mod = saved
}

func (ck *checker) stmts(stmts []syntax.Stmt) {
	for _, s := range stmts {
		switch s := s.(type) {
		case *syntax.LetStmt:
			if !ck.in.cfgAttrs(s.Attrs) {
				continue
			}
			if s.Init != nil {
				ck.expr(s.Init)
			}
			if s.Else != nil {
				ck.block(s.Else)
			}
			ck.ty(s.Type)
			ck.pat(s.Pat)
		case *syntax.ExprStmt:
			ck.expr(s.Expr)
		case *syntax.ItemStmt:
			ck.item(s.Item)
		case *syntax.MacroStmt:
			if !ck.in.cfgAttrs(s.Attrs) {
				continue
			}
			var ex stmtExpansion
			ok := false
			ck.guard(func() {
				ex = ck.in.expandStmtMacro(s.Mac, ck.frame())
				ok = true
			})
			if !ok {
				continue
			}
			if ex.expr != nil {
				ck.expr(ex.expr)
			} else {
				ck.stmts(ex.stmts)
			}
		}
	}
}

// cond checks an if/while condition, binding the variables of its `let`s
// (they scope over the body that follows).
func (ck *checker) cond(e syntax.Expr) {
	switch c := e.(type) {
	case *syntax.LetExpr:
		ck.expr(c.X)
		ck.pat(c.Pat)
	case *syntax.BinaryExpr:
		if c.Op == "&&" {
			ck.cond(c.L)
			ck.cond(c.R)
			return
		}
		ck.expr(e)
	case *syntax.ParenExpr:
		ck.cond(c.X)
	default:
		ck.expr(e)
	}
}

func (ck *checker) exprs(es []syntax.Expr) {
	for _, e := range es {
		ck.expr(e)
	}
}

func (ck *checker) expr(e syntax.Expr) {
	switch e := e.(type) {
	case nil:
	case *syntax.PathExpr:
		ck.valuePath(e.Path)
	case *syntax.LitExpr, *syntax.UnderscoreExpr, *syntax.ContinueExpr:
	case *syntax.UnaryExpr:
		ck.expr(e.X)
	case *syntax.RefExpr:
		ck.expr(e.X)
	case *syntax.BinaryExpr:
		ck.expr(e.L)
		ck.expr(e.R)
	case *syntax.AssignExpr:
		ck.expr(e.L)
		ck.expr(e.R)
	case *syntax.CastExpr:
		ck.expr(e.X)
		ck.ty(e.Type)
	case *syntax.TypeAscribeExpr:
		ck.expr(e.X)
	case *syntax.CallExpr:
		ck.expr(e.Fn)
		ck.exprs(e.Args)
	case *syntax.MethodCallExpr:
		ck.expr(e.Recv)
		ck.genericArgs(e.Turbo)
		ck.exprs(e.Args)
	case *syntax.FieldExpr:
		ck.expr(e.X)
	case *syntax.IndexExpr:
		ck.expr(e.X)
		ck.expr(e.Index)
	case *syntax.TryExpr:
		ck.expr(e.X)
	case *syntax.AwaitExpr:
		ck.expr(e.X)
	case *syntax.RangeExpr:
		ck.expr(e.Lo)
		ck.expr(e.Hi)
	case *syntax.TupleExpr:
		ck.exprs(e.Elems)
	case *syntax.ParenExpr:
		ck.expr(e.X)
	case *syntax.ArrayExpr:
		ck.exprs(e.Elems)
	case *syntax.ArrayRepeatExpr:
		ck.expr(e.Elem)
		ck.expr(e.Len)
	case *syntax.StructExpr:
		if p := e.Path; p != nil && len(p.Segments) == 1 && !p.Global && p.QSelf == nil {
			ck.genericArgs(p.Segments[0].Args)
			if !ck.typeNameKnown(p.Segments[0].Name) {
				ck.errorf(p.Pos, "E0422", "cannot find struct, variant or union type `%s` in this scope", p.Segments[0].Name)
			}
		} else {
			ck.typePath(p, false)
		}
		for _, f := range e.Fields {
			ck.expr(f.Value)
		}
		ck.expr(e.Base)
	case *syntax.BlockExpr:
		ck.block(e)
	case *syntax.IfExpr:
		mark := len(ck.vars)
		ck.cond(e.Cond)
		ck.block(e.Then)
		ck.vars = ck.vars[:mark]
		ck.expr(e.Else)
	case *syntax.LetExpr:
		ck.expr(e.X)
		ck.pat(e.Pat)
	case *syntax.WhileExpr:
		mark := len(ck.vars)
		ck.cond(e.Cond)
		ck.block(e.Body)
		ck.vars = ck.vars[:mark]
	case *syntax.LoopExpr:
		ck.block(e.Body)
	case *syntax.ForExpr:
		ck.expr(e.Iter)
		mark := len(ck.vars)
		ck.pat(e.Pat)
		ck.block(e.Body)
		ck.vars = ck.vars[:mark]
	case *syntax.MatchExpr:
		ck.expr(e.X)
		for _, arm := range e.Arms {
			if !ck.in.cfgAttrs(arm.Attrs) {
				continue
			}
			mark := len(ck.vars)
			ck.pat(arm.Pat)
			ck.expr(arm.Guard)
			ck.expr(arm.Body)
			ck.vars = ck.vars[:mark]
		}
	case *syntax.ClosureExpr:
		mark := len(ck.vars)
		for _, p := range e.Params {
			ck.ty(p.Type)
			ck.pat(p.Pat)
		}
		ck.ty(e.Ret)
		ck.expr(e.Body)
		ck.vars = ck.vars[:mark]
	case *syntax.ReturnExpr:
		ck.expr(e.X)
	case *syntax.BreakExpr:
		ck.expr(e.X)
	case *syntax.YieldExpr:
		ck.expr(e.X)
	case *syntax.BoxExpr:
		ck.expr(e.X)
	case *syntax.MacroExpr:
		var x syntax.Expr
		ck.guard(func() { x = ck.in.expandExprMacro(e.Mac, ck.frame()) })
		ck.expr(x)
	case *syntax.BuiltinExpr:
		ck.exprs(e.Args)
		if e.Fmt != nil {
			ck.exprs(e.Fmt.Args)
		}
	case *syntax.FormatArgsExpr:
		ck.exprs(e.Args)
	}
}
