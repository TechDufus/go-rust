package interp

import (
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/TechDufus/go-rust/syntax"
)

func itemAttrs(it syntax.Item) []syntax.Attr {
	switch it := it.(type) {
	case *syntax.FnItem:
		return it.Attrs
	case *syntax.StructItem:
		return it.Attrs
	case *syntax.EnumItem:
		return it.Attrs
	case *syntax.ImplItem:
		return it.Attrs
	case *syntax.TraitItem:
		return it.Attrs
	case *syntax.TypeAliasItem:
		return it.Attrs
	case *syntax.ConstItem:
		return it.Attrs
	case *syntax.StaticItem:
		return it.Attrs
	case *syntax.ModItem:
		return it.Attrs
	case *syntax.UseItem:
		return it.Attrs
	case *syntax.ExternCrateItem:
		return it.Attrs
	case *syntax.ExternBlockItem:
		return it.Attrs
	case *syntax.MacroRulesItem:
		return it.Attrs
	case *syntax.Macro2Item:
		return it.Attrs
	case *syntax.MacroItem:
		return it.Attrs
	}
	return nil
}

func hasAttr(attrs []syntax.Attr, name string) bool {
	for _, a := range attrs {
		if a.Path == name {
			return true
		}
	}
	return false
}

// loadCrate builds the module tree of a parsed crate.
func (in *Interp) loadCrate(name string, f *syntax.File, path string) (*Crate, error) {
	return in.loadCrateWithEnvs(name, f, path, nil)
}

func (in *Interp) loadCrateWithEnvs(name string, f *syntax.File, path string, envs map[string]string) (c *Crate, err error) {
	defer func() {
		if r := recover(); r != nil {
			switch e := r.(type) {
			case *CompileError:
				err = e
			case *syntax.Error:
				err = e
			default:
				panic(r)
			}
		}
	}()
	c = &Crate{Name: name, Edition: syntax.Edition2021, Envs: envs, Cfg: in.g.cfgFlags}
	if name != "std" {
		c.Edition = in.g.edition
	}
	root := newModule(name, nil, c)
	root.Path = "crate"
	if name == "std" {
		root.Path = "std"
	}
	if path != "" {
		root.Dir = filepath.Dir(path)
		root.File = path
	}
	c.Root = root
	in.g.loadingRoot = root
	if !in.cfgAttrs(f.Attrs) {
		return c, nil
	}
	if name != "std" {
		in.g.deferring = true
		if in.g.recoverParse {
			in.g.recoverItemMacros = in.isRootMainFile(f)
		}
	}
	in.collectItems(root, f.Items)
	// A #[macro_export] macro defined anywhere (a fn body, an anonymous
	// const in a type) is at the crate root.
	if name != "std" {
		visitSyntax(f, func(n any) bool {
			if it, ok := n.(*syntax.MacroRulesItem); ok && hasAttr(it.Attrs, "macro_export") && root.Macros[it.Name] == nil && in.cfgAttrs(it.Attrs) {
				md := in.newMacroDef(it.Name, it.Rules, root)
				md.item = it
				root.Macros[it.Name] = md
			}
			return true
		})
	}
	// A deferred macro may expand into more deferred macros; bound the
	// rounds so mutually deferring macros cannot loop forever.
	for round, progress := 0, true; progress && len(in.g.deferred) > 0 && round < 64; round++ {
		progress = false
		pending := in.g.deferred
		in.g.deferred = nil
		for _, d := range pending {
			ready := false
			switch it := d.it.(type) {
			case *syntax.MacroItem:
				ready = in.findMacro(it.Mac.Path, d.m) != nil
			case *syntax.ImplItem:
				ready = !in.hasUnresolvedItemMacro(d.m, it.Items)
			case *syntax.TraitItem:
				ready = !in.hasUnresolvedItemMacro(d.m, it.Items)
			}
			if ready {
				progress = true
			}
			in.collectItem(d.m, d.it)
		}
	}
	in.g.deferring = false
	for _, d := range in.g.deferred {
		in.collectItem(d.m, d.it) // reports the unresolved macro
	}
	in.g.deferred = nil
	if name != "std" {
		// std impls are registered by loadStd once natives and the prelude exist.
		in.finishModules(root)
		// Impls inside function bodies are global: register them now, not
		// when the body first runs.
		for _, fb := range in.g.implBodies {
			in.blockModule(fb.body, &Frame{mod: fb.mod})
		}
		in.g.implBodies = nil
	}
	return c, nil
}

// collectItems registers items into module m.
func (in *Interp) collectItems(m *Module, items []syntax.Item) {
	for _, it := range items {
		in.collectItem(m, it)
	}
}

func (in *Interp) collectItem(m *Module, it syntax.Item) {
	attrs := itemAttrs(it)
	if !in.cfgAttrs(attrs) || hasAttr(attrs, "test") {
		return
	}
	if in.expandAttrProcMacro(m, it) {
		return
	}
	if m.Crate.Name != "std" {
		if name, bits, pub := itemDecl(it); bits != 0 {
			if !pub {
				m.markPrivate(name, bits)
			} else if m.private[name]&bits != 0 {
				// A `pub` item owns its namespaces: an earlier private `use` of the
				// same name (`use core::hash; pub fn hash`) only kept a placeholder there.
				m.private[name] &^= bits
			}
		}
	}
	switch it := it.(type) {
	case *syntax.FnItem:
		in.filterFnParams(it)
		fd := &FnDef{Name: it.Name, Item: it, Mod: m}
		in.noteImplBody(it, m)
		m.Values[it.Name] = fd
		if it.Body != nil {
			// `#[no_mangle]` / `#[export_name = ".."]` define a symbol that
			// `extern` declarations in the program link against.
			sym := ""
			if hasAttr(it.Attrs, "no_mangle") {
				sym = it.Name
			}
			if s := attrString(it.Attrs, "export_name"); s != "" {
				sym = s
			}
			if sym != "" {
				if in.g.exports == nil {
					in.g.exports = map[string]*FnDef{}
				}
				in.g.exports[sym] = fd
			}
		}
	case *syntax.StructItem:
		def := in.newStructDef(m, it)
		m.Types[it.Name] = def
		if it.Kind != syntax.NamedFields {
			m.Values[it.Name] = def
		}
		in.expandDeriveProcMacros(m, it)
	case *syntax.EnumItem:
		m.Types[it.Name] = in.newEnumDef(m, it)
		in.expandDeriveProcMacros(m, it)
	case *syntax.TraitItem:
		if in.g.deferring && in.hasUnresolvedItemMacro(m, it.Items) {
			in.g.deferred = append(in.g.deferred, deferredMacro{m, it})
			return
		}
		m.Types[it.Name] = in.newTraitDef(m, it)
	case *syntax.ImplItem:
		if in.g.deferring && in.hasUnresolvedItemMacro(m, it.Items) {
			in.g.deferred = append(in.g.deferred, deferredMacro{m, it})
			return
		}
		m.pendingImpls = append(m.pendingImpls, in.newImpl(m, it))
	case *syntax.TypeAliasItem:
		ta := &TypeAlias{Name: it.Name, Item: it, Mod: m}
		for _, gp := range it.Generics.Params {
			if gp.Kind != syntax.LifetimeParam {
				ta.Generics = append(ta.Generics, gp.Name)
			}
		}
		m.Types[it.Name] = ta
	case *syntax.ConstItem:
		if it.Name == "_" {
			if blk, ok := it.Value.(*syntax.BlockExpr); ok {
				in.loadConstBlockItems(m, blk)
			}
			return
		}
		m.Values[it.Name] = &ConstDef{Name: it.Name, Pos: it.Pos, Type: it.Type, Expr: it.Value, Mod: m}
		if blk, ok := it.Value.(*syntax.BlockExpr); ok {
			in.loadConstBlockItems(m, blk)
		}
	case *syntax.StaticItem:
		m.Values[it.Name] = &ConstDef{Name: it.Name, Pos: it.Pos, Type: it.Type, Expr: it.Value, Mod: m, Static: true, Mut: it.Mut}
	case *syntax.ModItem:
		child := newModule(it.Name, m, m.Crate)
		child.fromMacro = in.g.inMacroExpand > 0
		m.Types[it.Name] = child
		if it.Inline {
			child.inline = true
			pathAttr := attrString(it.Attrs, "path")
			if pathAttr == "" {
				pathAttr = attrString(it.InnerAttrs, "path")
			}
			if pathAttr != "" {
				child.Dir = filepath.Join(m.Dir, pathAttr)
			} else {
				child.Dir = filepath.Join(m.Dir, it.Name)
			}
			if !in.cfgAttrs(it.InnerAttrs) {
				return
			}
			in.collectItems(child, it.Items)
		} else {
			in.loadModFile(m, child, it)
		}
		if hasAttr(it.Attrs, "macro_use") {
			// Textual macro scope continues past a #[macro_use] module.
			for name, md := range child.Macros {
				m.Macros[name] = md
			}
		}
	case *syntax.UseItem:
		in.addUse(m, it.Tree, nil, it.Vis.Pub)
		in.recordUses(m, it.Tree, nil, nil, it)
	case *syntax.ExternCrateItem:
		name := it.Name
		if it.Rename != "" {
			name = it.Rename
		}
		var targetMod *Module
		switch it.Name {
		case "std", "core", "alloc":
			targetMod = in.g.std.Root
		case "self":
			targetMod = m.Crate.Root
		default:
			if ext, ok := in.g.externs[it.Name]; ok {
				targetMod = ext.Root
				if hasAttr(it.Attrs, "macro_use") {
					for mname, md := range ext.Root.Macros {
						m.Macros[mname] = md
					}
				}
			} else {
				fail(it.Pos, "can't find crate for `%s`", it.Name)
			}
		}
		m.Types[name] = targetMod
		if m == m.Crate.Root {
			if m.Crate.Externs == nil {
				m.Crate.Externs = map[string]*Module{}
			}
			m.Crate.Externs[name] = targetMod
		}
	case *syntax.ExternBlockItem:
		for _, sub := range it.Items {
			switch f := sub.(type) {
			case *syntax.FnItem:
				m.Values[f.Name] = &FnDef{Name: f.Name, Item: f, Mod: m, Foreign: true}
			case *syntax.StaticItem:
				// Foreign statics have no initializer; reading one fails.
				m.Values[f.Name] = &ConstDef{Name: f.Name, Type: f.Type, Mod: m, Static: true, Mut: f.Mut}
			}
		}
	case *syntax.MacroRulesItem:
		md := in.newMacroDef(it.Name, it.Rules, m)
		md.item = it
		m.Macros[it.Name] = md
		if hasAttr(it.Attrs, "macro_export") {
			m.Crate.Root.Macros[it.Name] = md
		}
	case *syntax.Macro2Item:
		m.Macros[it.Name] = in.newMacroDef(it.Name, it.Rules, m)
	case *syntax.MacroItem:
		if in.g.deferring && in.findMacro(it.Mac.Path, m) == nil {
			// The macro may come from a later expansion (a #[macro_export]
			// inside another macro); retry once the crate is collected.
			in.g.deferred = append(in.g.deferred, deferredMacro{m, it})
			return
		}
		func() {
			in.g.inMacroExpand++
			defer func() { in.g.inMacroExpand-- }()
			for _, sub := range in.expandItemMacroRecover(it.Mac, m) {
				in.collectItem(m, sub)
			}
		}()
	}
}

// deferredMacro is an item whose macro definition was not yet visible.
type deferredMacro struct {
	m  *Module
	it syntax.Item
}

func attrString(attrs []syntax.Attr, name string) string {
	for _, a := range attrs {
		if a.Path == name && len(a.Tokens) == 2 && a.Tokens[0].Is("=") {
			return a.Tokens[1].Val
		}
	}
	return ""
}

func (in *Interp) loadModFile(parent, child *Module, it *syntax.ModItem) {
	dir := parent.Dir
	if d, ok := in.g.modBase[it]; ok {
		dir = d
	}
	candidates := []string{
		filepath.Join(dir, it.Name+".rs"),
		filepath.Join(dir, it.Name, "mod.rs"),
	}
	if p := attrString(it.Attrs, "path"); p != "" {
		// #[path] is relative to the directory of the file the declaration
		// is in, or, inside inline modules, to theirs.
		base := dir
		if _, inc := in.g.modBase[it]; !inc && !parent.inline && parent.File != "" {
			base = filepath.Dir(parent.File)
		}
		candidates = []string{filepath.Join(base, p)}
	}
	for _, c := range candidates {
		src, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		if in.g.fileSources == nil {
			in.g.fileSources = map[string]string{}
		}
		in.g.fileSources[c] = string(src)
		f, err := syntax.ParseFile(c, string(src), in.g.edition)
		if err != nil {
			panic(err)
		}
		// A module file found through #[path] or as `mod.rs` owns its
		// directory; `name.rs` puts its children under `name/`.
		child.File = c
		if filepath.Base(c) == "mod.rs" || attrString(it.Attrs, "path") != "" {
			child.Dir = filepath.Dir(c)
		} else {
			child.Dir = filepath.Join(dir, it.Name)
		}
		if !in.cfgAttrs(f.Attrs) {
			// `#![cfg(false)]` inside the file removes the module itself.
			if parent.Types[it.Name] == child {
				delete(parent.Types, it.Name)
			}
			if in.g.cfgOffMods == nil {
				in.g.cfgOffMods = map[*syntax.ModItem]bool{}
			}
			in.g.cfgOffMods[it] = true
			return
		}
		in.collectItems(child, f.Items)
		return
	}
	failCode(it.Pos, "E0583", "file not found for module `%s`", it.Name)
}

// addUse registers the imports of a use tree.
func (in *Interp) addUse(m *Module, t *syntax.UseTree, prefix []string, pub bool) {
	path := append(append([]string(nil), prefix...), t.Path...)
	if t.Glob {
		m.Globs = append(m.Globs, &importRef{Path: path, From: m, pub: pub})
		return
	}
	if t.Nested {
		for _, c := range t.Children {
			in.addUse(m, c, path, pub)
		}
		return
	}
	if len(path) == 0 {
		return
	}
	name := path[len(path)-1]
	importPath := path
	if name == "self" {
		importPath = path[:len(path)-1]
		if len(importPath) == 0 {
			if t.Rename == "" {
				if in.g.recoverParse {
					return
				}
				failCode(syntax.Pos{}, "E0431", "`self` import can only appear in an import list with a non-empty prefix")
			}
			importPath = []string{"self"} // `use self as m;`: the current module
		}
		name = importPath[len(importPath)-1]
	}
	if t.Rename != "" {
		name = t.Rename
	}
	if name == "_" {
		return
	}
	isProcMacroCrate := false
	if len(importPath) >= 2 {
		if ext, ok := in.g.externs[importPath[0]]; ok && ext != nil && ext.Root != nil && len(ext.Root.Types) == 0 && len(ext.Root.Values) == 0 && len(ext.Root.Macros) > 0 {
			isProcMacroCrate = true
		}
	}
	if isProcMacroCrate {
		m.Macros[name] = &MacroDef{Name: name, importPath: importPath, importFrom: m}
		return
	}
	var bits uint8
	if _, exists := m.Types[name]; !exists {
		m.Types[name] = &importRef{Path: importPath, From: m, ns: nsType}
		bits |= 1 << nsType
	}
	if _, exists := m.Values[name]; !exists {
		m.Values[name] = &importRef{Path: importPath, From: m, ns: nsValue}
		bits |= 1 << nsValue
	}
	if !pub && m.Crate.Name != "std" && bits != 0 {
		m.markPrivate(name, bits)
	}
	if _, exists := m.Macros[name]; !exists {
		m.Macros[name] = &MacroDef{Name: name, importPath: importPath, importFrom: m}
	}
}

// itemDecl returns the name an item declares, with a bit per namespace it
// occupies (0 for unnamed items), and whether it is `pub`.
func itemDecl(it syntax.Item) (string, uint8, bool) {
	const ty, val = 1 << nsType, 1 << nsValue
	switch it := it.(type) {
	case *syntax.FnItem:
		return it.Name, val, it.Vis.Pub
	case *syntax.StructItem:
		if it.Kind == syntax.NamedFields {
			return it.Name, ty, it.Vis.Pub
		}
		return it.Name, ty | val, it.Vis.Pub
	case *syntax.EnumItem:
		return it.Name, ty, it.Vis.Pub
	case *syntax.TraitItem:
		return it.Name, ty, it.Vis.Pub
	case *syntax.TypeAliasItem:
		return it.Name, ty, it.Vis.Pub
	case *syntax.ConstItem:
		if it.Name != "_" {
			return it.Name, val, it.Vis.Pub
		}
	case *syntax.StaticItem:
		return it.Name, val, it.Vis.Pub
	case *syntax.ModItem:
		return it.Name, ty, it.Vis.Pub
	}
	return "", 0, false
}

// useRecord is one imported path, kept for the static checker.
type useRecord struct {
	mod    *Module
	path   []string
	segPos []syntax.Pos // the position of each segment of path
	glob   bool
	pos    syntax.Pos
	leaf   syntax.Pos // the use tree naming this import
	rename string     // `as name` ("" when absent)
	self   bool       // `a::b::{self}`: path names the module itself
	item   *syntax.UseItem
}

func (in *Interp) recordUses(m *Module, t *syntax.UseTree, prefix []string, prefixPos []syntax.Pos, it *syntax.UseItem) {
	if m.Crate == in.g.std {
		return
	}
	path := append(append([]string(nil), prefix...), t.Path...)
	segPos := append(append([]syntax.Pos(nil), prefixPos...), t.SegPos...)
	if t.Nested {
		if len(t.Children) == 0 && len(path) > 0 {
			// `use a::b::{};` imports nothing, but a::b must still be a module.
			in.g.emptyUses = append(in.g.emptyUses, useRecord{mod: m, path: path, segPos: segPos, pos: it.Pos, leaf: t.Pos, item: it, self: true})
		}
		for _, c := range t.Children {
			in.recordUses(m, c, path, segPos, it)
		}
		return
	}
	self := false
	if len(path) > 0 && path[len(path)-1] == "self" && !t.Glob {
		path, segPos = path[:len(path)-1], segPos[:len(segPos)-1]
		self = true
	}
	if len(path) > 0 {
		in.g.uses = append(in.g.uses, useRecord{mod: m, path: path, segPos: segPos, glob: t.Glob, pos: it.Pos, leaf: t.Pos, rename: t.Rename, item: it, self: self})
	}
}

// segAt returns the position of the i-th segment of u's path (the use
// tree's when unknown).
func (u useRecord) segAt(i int) syntax.Pos {
	if i >= 0 && i < len(u.segPos) && u.segPos[i].Line > 0 {
		return u.segPos[i]
	}
	return u.leaf
}

// finishModules registers impls once every module has been collected.
func (in *Interp) finishModules(root *Module) {
	var walk func(m *Module)
	seen := map[*Module]bool{}
	walk = func(m *Module) {
		if seen[m] {
			return
		}
		seen[m] = true
		in.settleModule(m)
		// Children in name order: impl registration stops at the first
		// error, which must not depend on map iteration.
		var names []string
		for name, t := range m.Types {
			if c, ok := t.(*Module); ok && c.Parent == m {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			walk(m.Types[name].(*Module))
		}
	}
	walk(root)
}

func genericNames(g syntax.Generics) []string {
	var names []string
	for _, p := range g.Params {
		if p.Kind != syntax.LifetimeParam {
			names = append(names, p.Name)
		}
	}
	return names
}

func (in *Interp) cfgGenericNames(g syntax.Generics) []string {
	var names []string
	for _, p := range g.Params {
		if p.Kind != syntax.LifetimeParam && in.cfgAttrs(p.Attrs) {
			names = append(names, p.Name)
		}
	}
	return names
}

func (in *Interp) newStructDef(m *Module, it *syntax.StructItem) *TypeDef {
	def := &TypeDef{
		Name: it.Name, Path: it.Name, Kind: TDStruct, Mod: m, Item: it,
		SKind: it.Kind, Generics: in.cfgGenericNames(it.Generics), FieldIdx: map[string]int{},
	}
	if it.Union {
		def.Kind = TDUnion
	}
	for _, f := range it.Fields {
		if !in.cfgAttrs(f.Attrs) {
			continue
		}
		i := len(def.Fields)
		name := f.Name
		if name == "" {
			name = itoa(i)
		}
		def.Fields = append(def.Fields, FieldDef{Name: name, Type: f.Type, Default: f.Default, Private: !f.Vis.Pub})
		def.FieldIdx[name] = i
	}
	def.Derives = derives(it.Attrs)
	return def
}

func (in *Interp) newEnumDef(m *Module, it *syntax.EnumItem) *TypeDef {
	def := &TypeDef{
		Name: it.Name, Path: it.Name, Kind: TDEnum, Mod: m, Item: it,
		Generics: genericNames(it.Generics), VariantIdx: map[string]int{},
	}
	def.ReprInt = IUnk
	for _, a := range it.Attrs {
		if a.Path == "repr" {
			for _, t := range reprTokens(a) {
				if k, ok := intKindByName(t.Text); ok {
					def.ReprInt = k
				}
			}
		}
	}
	var next int64
	pending := false
	for _, v := range it.Variants {
		if !in.cfgAttrs(v.Attrs) {
			continue
		}
		i := len(def.Variants)
		vd := &VariantDef{Def: def, Name: v.Name, Idx: i, Kind: v.Kind, FieldIdx: map[string]int{}}
		for _, f := range v.Fields {
			if !in.cfgAttrs(f.Attrs) {
				continue
			}
			j := len(vd.Fields)
			name := f.Name
			if name == "" {
				name = itoa(j)
			}
			vd.Fields = append(vd.Fields, FieldDef{Name: name, Type: f.Type})
			vd.FieldIdx[name] = j
		}
		switch {
		case pending || v.Discriminant != nil && !isLiteralDisc(v.Discriminant):
			// Settled once the module's items all exist (see settleModule).
			pending = true
			vd.discExpr = v.Discriminant
			vd.discState = discDeferred
		case v.Discriminant != nil:
			next = in.evalConstExpr(v.Discriminant, m, nil).Int64()
			fallthrough
		default:
			vd.Disc = next
			next++
		}
		if vd.Kind == syntax.UnitStruct {
			vd.unit = &Enum{Def: def, V: i}
		}
		def.Variants = append(def.Variants, vd)
		def.VariantIdx[v.Name] = i
	}
	def.Derives = derives(it.Attrs)
	if pending {
		m.pendingEnums = append(m.pendingEnums, def)
	}
	return def
}

// isLiteralDisc reports whether a discriminant is a plain (possibly
// negated) literal that can be evaluated before other items exist.
func isLiteralDisc(e syntax.Expr) bool {
	if u, ok := e.(*syntax.UnaryExpr); ok && u.Op == "-" {
		e = u.X
	}
	_, ok := e.(*syntax.LitExpr)
	return ok
}

// settleModule registers m's collected impls and evaluates its deferred
// enum discriminants.
func (in *Interp) settleModule(m *Module) {
	for _, im := range m.pendingImpls {
		in.registerImpl(im)
	}
	m.pendingImpls = nil
	enums := m.pendingEnums
	m.pendingEnums = nil
	for _, def := range enums {
		for _, vd := range def.Variants {
			if in.g.recoverParse && m.Crate != in.g.std {
				in.discOfRecover(vd, enums, m.isBlock)
			} else {
				in.discOf(vd)
			}
		}
	}
}

// discOfRecover is discOf for `gorust check`: a Rust panic while evaluating
// the discriminant (overflow, division by zero, panic!) is recorded for the
// checker to report, and the load goes on. A discriminant may evaluate
// others of enums (`B = E::A as isize + 1`): every variant of enums left
// mid-evaluation is settled, and the panic is recorded on the variants whose
// expression raised it (else on vd), so no bogus E0391 cycle follows.
func (in *Interp) discOfRecover(vd *VariantDef, enums []*TypeDef, inBlock bool) {
	depth := in.depth
	tracked, trackLoc, mutPlace, callerMod, callerFr := in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		p, ok := r.(*RustPanic)
		if !ok {
			if inBlock {
				if ce, ok := r.(*CompileError); ok && ce.Code != "E0391" {
					// Let the static checker report unresolved names / E0435 in
					// local enum discriminants instead of aborting during load.
					in.depth, in.ctl = depth, ctlNone
					in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr = tracked, trackLoc, mutPlace, callerMod, callerFr
					for _, def := range enums {
						for _, v := range def.Variants {
							if v.discState == discEvaluating {
								v.Disc, v.discState = 0, discKnown
							}
						}
					}
					return
				}
			}
			panic(r)
		}
		in.depth, in.ctl = depth, ctlNone
		in.tracked, in.trackLoc, in.mutPlace, in.callerMod, in.callerFr = tracked, trackLoc, mutPlace, callerMod, callerFr
		recorded := false
		for _, def := range enums {
			for _, v := range def.Variants {
				if v.discState != discEvaluating {
					continue
				}
				v.Disc, v.discState = 0, discKnown
				if v.discExpr != nil && syntaxHasPos(v.discExpr, p.Pos) {
					v.discPanic, recorded = p, true
				}
			}
		}
		if !recorded {
			vd.discPanic = p
		}
	}()
	in.discOf(vd)
}

// syntaxHasPos reports whether a node under root starts at pos.
func syntaxHasPos(root syntax.Expr, pos syntax.Pos) bool {
	found := false
	visitSyntax(root, func(n any) bool {
		if e, ok := n.(syntax.Expr); ok && e.ExprPos() == pos {
			found = true
		}
		return !found
	})
	return found
}

// Variant discriminant states.
const (
	discKnown      = iota // Disc holds the value
	discDeferred          // not yet evaluated
	discEvaluating        // being evaluated (a repeat is a cycle)
)

// discOf returns a variant's discriminant, evaluating a deferred one, which
// may refer to later variants (`X = Boo::Y as isize * 2`).
func (in *Interp) discOf(vd *VariantDef) int64 {
	switch vd.discState {
	case discKnown:
		return vd.Disc
	case discEvaluating:
		failCode(vd.Def.Item.ItemPos(), "E0391", "cycle evaluating the discriminant of `%s::%s`", vd.Def.Name, vd.Name)
	}
	vd.discState = discEvaluating
	switch {
	case vd.discExpr != nil:
		// `Self` in a discriminant names the enum (`B = Self::A as isize + 1`).
		fr := &Frame{mod: vd.Def.Mod, selfTy: defTy(vd.Def)}
		v := in.eval(vd.discExpr, fr, nil)
		if in.ctl != ctlNone {
			in.ctl = ctlNone
			v = in.ctlVal
		}
		vd.Disc = v.Int64()
	case vd.Idx == 0:
		vd.Disc = 0
	default:
		vd.Disc = in.discOf(vd.Def.Variants[vd.Idx-1]) + 1
	}
	vd.discState = discKnown
	return vd.Disc
}

func derives(attrs []syntax.Attr) map[string]bool {
	d := map[string]bool{}
	for _, a := range attrs {
		if a.Path != "derive" {
			continue
		}
		for _, t := range a.Tokens {
			if t.Kind == syntax.Ident {
				d[t.Text] = true
			}
		}
	}
	return d
}

func (in *Interp) newTraitDef(m *Module, it *syntax.TraitItem) *TraitDef {
	td := &TraitDef{
		Name: it.Name, Path: it.Name, Item: it, Mod: m,
		Params: genericNames(it.Generics),
		Fns:    map[string]*FnDef{}, Consts: map[string]*syntax.ConstItem{},
		Types: map[string]*syntax.TypeAliasItem{},
	}
	for _, sub := range it.Items {
		if !in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch s := sub.(type) {
		case *syntax.FnItem:
			in.filterFnParams(s)
			td.Fns[s.Name] = &FnDef{Name: s.Name, Item: s, Mod: m, Trait: td}
		case *syntax.ConstItem:
			td.Consts[s.Name] = s
		case *syntax.TypeAliasItem:
			td.Types[s.Name] = s
		case *syntax.MacroItem:
			for _, x := range in.expandItemMacroRecover(s.Mac, m) {
				if f, ok := x.(*syntax.FnItem); ok {
					in.filterFnParams(f)
					td.Fns[f.Name] = &FnDef{Name: f.Name, Item: f, Mod: m, Trait: td}
				}
			}
		}
	}
	return td
}

func (in *Interp) filterFnParams(fn *syntax.FnItem) {
	if fn == nil || len(fn.Sig.Params) == 0 {
		return
	}
	hasCfg := false
	for _, p := range fn.Sig.Params {
		if len(p.Attrs) > 0 {
			hasCfg = true
			break
		}
	}
	if !hasCfg {
		return
	}
	kept := make([]syntax.Param, 0, len(fn.Sig.Params))
	for _, p := range fn.Sig.Params {
		if len(p.Attrs) > 0 && !in.cfgAttrs(p.Attrs) {
			continue
		}
		kept = append(kept, p)
	}
	fn.Sig.Params = kept
}

func (in *Interp) hasUnresolvedItemMacro(m *Module, items []syntax.Item) bool {
	for _, sub := range items {
		if !in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		if mi, ok := sub.(*syntax.MacroItem); ok {
			if in.findMacro(mi.Mac.Path, m) == nil {
				return true
			}
		}
	}
	return false
}

func (in *Interp) newImpl(m *Module, it *syntax.ImplItem) *Impl {
	im := &Impl{
		Item: it, Mod: m, Params: genericNames(it.Generics),
		TraitPath: it.Trait, SelfAST: it.SelfTy,
		Fns: map[string]*FnDef{}, Consts: map[string]*syntax.ConstItem{},
		Types: map[string]syntax.Type{},
	}
	var add func(items []syntax.Item)
	add = func(items []syntax.Item) {
		for _, sub := range items {
			if !in.cfgAttrs(itemAttrs(sub)) {
				continue
			}
			switch s := sub.(type) {
			case *syntax.FnItem:
				in.filterFnParams(s)
				im.Fns[s.Name] = &FnDef{Name: s.Name, Item: s, Mod: m, Impl: im}
				in.noteImplBody(s, m)
			case *syntax.ConstItem:
				im.Consts[s.Name] = s
			case *syntax.TypeAliasItem:
				im.Types[s.Name] = s.Type
			case *syntax.MacroItem:
				add(in.expandItemMacroRecover(s.Mac, m))
			}
		}
	}
	add(it.Items)
	return im
}

// fnBody is a function body that declares impls (see loadCrate).
type fnBody struct {
	body *syntax.BlockExpr
	mod  *Module
}

// noteImplBody records f's body if it declares impls at its top level.
func (in *Interp) noteImplBody(f *syntax.FnItem, m *Module) {
	if f.Body == nil {
		return
	}
	for _, s := range f.Body.Stmts {
		if is, ok := s.(*syntax.ItemStmt); ok {
			switch is.Item.(type) {
			case *syntax.ImplItem, *syntax.ModItem, *syntax.ConstItem:
				in.g.implBodies = append(in.g.implBodies, fnBody{f.Body, m})
				return
			}
		}
	}
}

// registerImpl resolves an impl's trait and self type and attaches it.
func (in *Interp) registerImpl(im *Impl) {
	shift := uint8(0)
	if im.Mod.Crate == in.g.std {
		shift = 2 // std methods are recorded in the upper bits
	}
	for name, f := range im.Fns {
		if sp := f.Item.Sig.SelfParam; sp != nil {
			if in.g.recvMut == nil {
				in.g.recvMut = map[string]uint8{}
			}
			if sp.Ref && sp.Mut && sp.Type == nil {
				in.g.recvMut[name] |= 1 << shift
			} else {
				in.g.recvMut[name] |= 2 << shift
			}
		}
	}
	if im.TraitPath != nil {
		t := in.resolvePathIn(im.TraitPath, nsType, im.Mod, nil)
		td, ok := t.(*TraitDef)
		if !ok {
			if p := im.TraitPath; t == nil && !p.Global {
				if len(p.Segments) == 1 || (len(p.Segments) > 1 && p.Segments[0].Name != "Self" && in.resolvePathIn(&syntax.Path{Segments: p.Segments[:len(p.Segments)-1]}, nsType, im.Mod, nil) == nil) {
					in.noteUnresolvedTraitImpl(im, p)
					return // unresolved trait: the static checker reports E0405/E0433
				}
			}
			if t == nil {
				failCode(im.TraitPath.Pos, "E0405", "cannot find trait `%s` in this scope", pathText(im.TraitPath))
			}
			failCode(im.TraitPath.Pos, "E0404", "expected trait, found %s", describeEntity(t))
		}
		im.Trait = td
		td.Impls = append(td.Impls, im)
		if im.Mod.Crate.Name != "std" {
			in.g.userImpls = append(in.g.userImpls, im)
		}
		if im.Mod.Crate != in.g.std {
			for _, tr := range append([]*TraitDef{td}, in.supertraits(td)...) {
				for name := range tr.Fns {
					in.g.noteUserMethod(name)
				}
				for name := range tr.Consts {
					in.g.noteUserMethod(name) // `i32::ID` through a user trait
				}
			}
		}
	}
	if im.Mod.Crate != in.g.std {
		for name := range im.Fns {
			in.g.noteUserMethod(name)
		}
		for name := range im.Consts {
			in.g.noteUserMethod(name)
		}
	}
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = &Ty{K: TyParam, Name: p}
	}
	selfTy := in.resolveTyIn(im.SelfAST, im.Mod, env, nil)
	if pt, ok := im.SelfAST.(*syntax.PathType); ok && pt.Path.QSelf != nil && (selfTy == nil || selfTy.K == TyInfer) && im.Trait != nil {
		// `impl Q for <dyn Q as Mirror>::Assoc`, a projection gorust cannot
		// normalize whose base is an object of the impl's own trait: the
		// object's built-in candidate wins, so the impl is never selected
		// (other unnormalized projections stay blanket impls).
		if q := in.resolveTyIn(pt.Path.QSelf, im.Mod, env, nil); q != nil && q.K == TyDyn {
			for _, tr := range q.Traits {
				if tr == im.Trait || slices.Contains(in.supertraits(tr), im.Trait) {
					return
				}
			}
		}
	}
	for selfTy.known() && (selfTy.Def == refDef || selfTy.Def == boxDef) && len(selfTy.Args) > 0 && selfTy.Args[0].known() {
		// impl Trait for &Foo / Box<Foo>: dispatch from Foo values as well.
		if selfTy.Def == refDef {
			selfTy = selfTy.Args[0]
			continue
		}
		break
	}
	switch {
	case selfTy.known():
		im.SelfDef = selfTy.Def
		selfTy.Def.Impls = append(selfTy.Def.Impls, im)
		selfTy.Def.methodCache = nil
		if refDepth(im.SelfAST) > 0 {
			selfTy.Def.hasRefImpls = true
		}
	case selfTy.K == TyDyn:
		// impl dyn Trait { ... }: methods callable on any implementor. An
		// impl of the object's own trait (or a supertrait) for it, which
		// rustc accepts only behind a projection, is never selected: the
		// built-in object candidate dispatches through the vtable.
		for _, tr := range selfTy.Traits {
			if im.Trait != nil && (im.Trait == tr || slices.Contains(in.supertraits(tr), im.Trait)) {
				continue
			}
			tr.dynImpls = append(tr.dynImpls, im)
		}
	default:
		// The prelude's own blanket impls (`impl<F: Future> IntoFuture for F`)
		// stay on their trait only: the checker treats every blanket impl as
		// possibly supplying any method, which would silence E0599.
		if im.Mod == nil || im.Mod.Crate != in.g.std {
			in.g.blanketImpls = append(in.g.blanketImpls, im)
		}
	}
	if im.Trait != nil && im.Trait.Name == "Drop" && im.Trait.Mod.Crate == in.g.std {
		// The prelude's own Drop impls (native-backend shims such as the
		// BinaryHeap PeekMut guard) do not make every program track drops.
		if im.Mod == nil || im.Mod.Crate != in.g.std {
			in.g.anyDrop = true
		}
		if im.SelfDef != nil {
			im.SelfDef.hasDrop = 1
		}
	}
}

func (in *Interp) noteUnresolvedTraitImpl(im *Impl, trPath *syntax.Path) {
	st := im.SelfAST
	for {
		rt, ok := st.(*syntax.RefType)
		if !ok {
			break
		}
		st = rt.Elem
	}
	pt, ok := st.(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return
	}
	ent := in.resolvePathIn(pt.Path, nsType, im.Mod, nil)
	if td, ok := ent.(*TypeDef); ok {
		td.hasUnresolvedTraitImpl = true
		if len(trPath.Segments) > 0 && trPath.Segments[len(trPath.Segments)-1].Name == "Deref" {
			td.hasDerefImpl = true
		}
	}
}

func describeEntity(e any) string {
	switch e.(type) {
	case nil:
		return "nothing"
	case *Module:
		return "module"
	case *TypeDef:
		return "type"
	case *TraitDef:
		return "trait"
	case *FnDef:
		return "function"
	}
	return "item"
}

// loadConstBlockItems collects items (especially trait `impl`s and `extern crate`
// hygiene wrappers) declared inside a module-level `const _: () = { ... };` block.
func (in *Interp) loadConstBlockItems(parent *Module, b *syntax.BlockExpr) {
	if b == nil {
		return
	}
	hasItem := false
	for _, s := range b.Stmts {
		switch s.(type) {
		case *syntax.ItemStmt, *syntax.MacroStmt:
			hasItem = true
		}
	}
	if !hasItem {
		return
	}
	bm := newModule("{const}", parent, parent.Crate)
	bm.Path = parent.Path
	bm.isBlock = true
	parent.ConstBlocks = append(parent.ConstBlocks, bm)
	if in.g.blockMods != nil {
		in.g.blockMods[b] = bm
	}
	in.loadConstBlockStmts(bm, b.Stmts, 0)
	// Hoist pending impls/enums to parent so settleModule registers them once sibling types exist.
	parent.pendingImpls = append(parent.pendingImpls, bm.pendingImpls...)
	bm.pendingImpls = nil
	parent.pendingEnums = append(parent.pendingEnums, bm.pendingEnums...)
	bm.pendingEnums = nil
}

// loadConstBlockStmts collects the items of a const block's statements into
// bm, expanding item-producing macro statements recursively (bitflags'
// `__impl_public_bitflags!` expands to `__impl_bitflags!`, which declares the
// inherent impl).
func (in *Interp) loadConstBlockStmts(bm *Module, stmts []syntax.Stmt, depth int) {
	if depth > 32 {
		return
	}
	for _, s := range stmts {
		switch st := s.(type) {
		case *syntax.ItemStmt:
			in.collectItem(bm, st.Item)
		case *syntax.MacroStmt:
			// Only expand macro statements that resolve to a non-std macro_rules! item (e.g. `_serde::__require_serde_not_serde_core!()`),
			// parsing as statements so expression-only macros like `foo!()` inside const blocks succeed cleanly.
			md := in.findMacro(st.Mac.Path, bm)
			if md == nil || md.builtin != "" || md.mod != nil && md.mod.Crate == in.g.std {
				continue
			}
			var sub []syntax.Stmt
			func() {
				defer func() {
					if r := recover(); r != nil {
						if _, ok := r.(*CompileError); !ok {
							panic(r)
						}
					}
				}()
				toks := in.expandUser(md, st.Mac)
				p := syntax.NewParser(in.g.file, toks)
				if parsed, err := p.ParseStmtsAll(); err == nil {
					sub = parsed
				}
			}()
			if sub == nil {
				continue
			}
			// Later expansions (checker, interpreter) reuse these statements
			// instead of collecting the items again.
			in.g.macroCache[st.Mac] = stmtExpansion{stmts: sub}
			in.loadConstBlockStmts(bm, sub, depth+1)
		}
	}
}

// blockModule returns the scope holding items declared inside a block.
func (in *Interp) blockModule(b *syntax.BlockExpr, fr *Frame) *Module {
	if m, ok := in.g.blockMods[b]; ok {
		return m
	}
	var items []syntax.Item
	for _, s := range b.Stmts {
		switch s := s.(type) {
		case *syntax.ItemStmt:
			items = append(items, s.Item)
		case *syntax.MacroStmt:
			// `thread_local! { static X: T = .. }` in a fn body declares
			// block-scoped statics, like an item macro.
			if isThreadLocal(s.Mac) && in.cfgAttrs(s.Attrs) {
				items = append(items, &syntax.MacroItem{ItemBase: syntax.ItemBase{Pos: s.Mac.Pos, Attrs: s.Attrs}, Mac: s.Mac})
			}
		}
	}
	if len(items) == 0 {
		in.g.blockMods[b] = nil
		return nil
	}
	m := newModule("{block}", fr.mod, fr.mod.Crate)
	m.Path = fr.mod.Path
	m.isBlock = true
	in.g.blockMods[b] = m
	in.collectItems(m, items)
	var settleRec func(*Module)
	settleRec = func(cur *Module) {
		in.settleModule(cur)
		for _, t := range cur.Types {
			if c, ok := t.(*Module); ok && c.Parent == cur {
				settleRec(c)
			}
		}
	}
	settleRec(m)
	return m
}

// ---------------------------------------------------------------------------
// cfg evaluation

func (in *Interp) cfgAttrs(attrs []syntax.Attr) bool {
	return syntax.CfgTrueWith(attrs, in.g.cfgFlags)
}
