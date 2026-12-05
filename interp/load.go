package interp

import (
	"os"
	"path/filepath"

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
func (in *Interp) loadCrate(name string, f *syntax.File, path string) (c *Crate, err error) {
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
	c = &Crate{Name: name}
	root := newModule(name, nil, c)
	root.Path = "crate"
	if name == "std" {
		root.Path = "std"
	}
	if path != "" {
		root.Dir = filepath.Dir(path)
	}
	c.Root = root
	in.g.loadingRoot = root
	if !in.cfgAttrs(f.Attrs) {
		return c, nil
	}
	in.collectItems(root, f.Items)
	if name != "std" {
		// std impls are registered by loadStd once natives and the prelude exist.
		in.finishModules(root)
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
	switch it := it.(type) {
	case *syntax.FnItem:
		m.Values[it.Name] = &FnDef{Name: it.Name, Item: it, Mod: m}
	case *syntax.StructItem:
		def := in.newStructDef(m, it)
		m.Types[it.Name] = def
		if it.Kind != syntax.NamedFields {
			m.Values[it.Name] = def
		}
	case *syntax.EnumItem:
		m.Types[it.Name] = in.newEnumDef(m, it)
	case *syntax.TraitItem:
		m.Types[it.Name] = in.newTraitDef(m, it)
	case *syntax.ImplItem:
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
			return
		}
		m.Values[it.Name] = &ConstDef{Name: it.Name, Type: it.Type, Expr: it.Value, Mod: m}
	case *syntax.StaticItem:
		m.Values[it.Name] = &ConstDef{Name: it.Name, Type: it.Type, Expr: it.Value, Mod: m, Static: true}
	case *syntax.ModItem:
		child := newModule(it.Name, m, m.Crate)
		m.Types[it.Name] = child
		if it.Inline {
			if pathAttr := attrString(it.Attrs, "path"); pathAttr != "" {
				child.Dir = filepath.Join(m.Dir, pathAttr)
			} else {
				child.Dir = filepath.Join(m.Dir, it.Name)
			}
			if !in.cfgAttrs(it.InnerAttrs) {
				return
			}
			in.collectItems(child, it.Items)
			return
		}
		in.loadModFile(m, child, it)
	case *syntax.UseItem:
		in.addUse(m, it.Tree, nil, it.Vis.Pub)
	case *syntax.ExternCrateItem:
		name := it.Name
		if it.Rename != "" {
			name = it.Rename
		}
		switch it.Name {
		case "std", "core", "alloc":
			m.Types[name] = in.g.std.Root
		case "self":
			m.Types[name] = m.Crate.Root
		default:
			fail(it.Pos, "can't find crate for `%s`", it.Name)
		}
	case *syntax.ExternBlockItem:
		for _, sub := range it.Items {
			if f, ok := sub.(*syntax.FnItem); ok {
				m.Values[f.Name] = &FnDef{Name: f.Name, Item: f, Mod: m}
			}
		}
	case *syntax.MacroRulesItem:
		md := in.newMacroDef(it.Name, it.Rules, m)
		m.Macros[it.Name] = md
		if hasAttr(it.Attrs, "macro_export") {
			m.Crate.Root.Macros[it.Name] = md
		}
	case *syntax.Macro2Item:
		m.Macros[it.Name] = in.newMacroDef(it.Name, it.Rules, m)
	case *syntax.MacroItem:
		for _, sub := range in.expandItemMacro(it.Mac, m) {
			in.collectItem(m, sub)
		}
	}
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
	candidates := []string{
		filepath.Join(parent.Dir, it.Name+".rs"),
		filepath.Join(parent.Dir, it.Name, "mod.rs"),
	}
	if p := attrString(it.Attrs, "path"); p != "" {
		candidates = []string{filepath.Join(parent.Dir, p)}
	}
	for _, c := range candidates {
		src, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		f, err := syntax.ParseFile(c, string(src))
		if err != nil {
			panic(err)
		}
		child.Dir = filepath.Join(parent.Dir, it.Name)
		if !in.cfgAttrs(f.Attrs) {
			return
		}
		in.collectItems(child, f.Items)
		return
	}
	fail(it.Pos, "file not found for module `%s`", it.Name)
}

// addUse registers the imports of a use tree.
func (in *Interp) addUse(m *Module, t *syntax.UseTree, prefix []string, pub bool) {
	path := append(append([]string(nil), prefix...), t.Path...)
	if t.Glob {
		m.Globs = append(m.Globs, &importRef{Path: path, From: m})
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
		name = importPath[len(importPath)-1]
	}
	if t.Rename != "" {
		name = t.Rename
	}
	if name == "_" {
		return
	}
	if _, exists := m.Types[name]; !exists {
		m.Types[name] = &importRef{Path: importPath, From: m, ns: nsType}
	}
	if _, exists := m.Values[name]; !exists {
		m.Values[name] = &importRef{Path: importPath, From: m, ns: nsValue}
	}
	if _, exists := m.Macros[name]; !exists {
		m.Macros[name] = &MacroDef{Name: name, importPath: importPath, importFrom: m}
	}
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
		for _, im := range m.pendingImpls {
			in.registerImpl(im)
		}
		m.pendingImpls = nil
		for _, t := range m.Types {
			if c, ok := t.(*Module); ok && c.Parent == m {
				walk(c)
			}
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

func (in *Interp) newStructDef(m *Module, it *syntax.StructItem) *TypeDef {
	def := &TypeDef{
		Name: it.Name, Path: it.Name, Kind: TDStruct, Mod: m, Item: it,
		SKind: it.Kind, Generics: genericNames(it.Generics), FieldIdx: map[string]int{},
	}
	if it.Union {
		def.Kind = TDUnion
	}
	for i, f := range it.Fields {
		name := f.Name
		if name == "" {
			name = itoa(i)
		}
		def.Fields = append(def.Fields, FieldDef{Name: name, Type: f.Type, Default: f.Default})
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
			for _, t := range a.Tokens {
				if k, ok := intKindByName(t.Text); ok {
					def.ReprInt = k
				}
			}
		}
	}
	var next int64
	for i, v := range it.Variants {
		vd := &VariantDef{Def: def, Name: v.Name, Idx: i, Kind: v.Kind, FieldIdx: map[string]int{}}
		for j, f := range v.Fields {
			name := f.Name
			if name == "" {
				name = itoa(j)
			}
			vd.Fields = append(vd.Fields, FieldDef{Name: name, Type: f.Type})
			vd.FieldIdx[name] = j
		}
		if v.Discriminant != nil {
			dv := in.evalConstExpr(v.Discriminant, m, nil)
			next = dv.Int64()
		}
		vd.Disc = next
		next++
		if vd.Kind == syntax.UnitStruct {
			vd.unit = &Enum{Def: def, V: i}
		}
		def.Variants = append(def.Variants, vd)
		def.VariantIdx[v.Name] = i
	}
	def.Derives = derives(it.Attrs)
	return def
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
		Types:  map[string]*syntax.TypeAliasItem{},
	}
	for _, sub := range it.Items {
		if !in.cfgAttrs(itemAttrs(sub)) {
			continue
		}
		switch s := sub.(type) {
		case *syntax.FnItem:
			td.Fns[s.Name] = &FnDef{Name: s.Name, Item: s, Mod: m, Trait: td}
		case *syntax.ConstItem:
			td.Consts[s.Name] = s
		case *syntax.TypeAliasItem:
			td.Types[s.Name] = s
		case *syntax.MacroItem:
			for _, x := range in.expandItemMacro(s.Mac, m) {
				if f, ok := x.(*syntax.FnItem); ok {
					td.Fns[f.Name] = &FnDef{Name: f.Name, Item: f, Mod: m, Trait: td}
				}
			}
		}
	}
	return td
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
				im.Fns[s.Name] = &FnDef{Name: s.Name, Item: s, Mod: m, Impl: im}
			case *syntax.ConstItem:
				im.Consts[s.Name] = s
			case *syntax.TypeAliasItem:
				im.Types[s.Name] = s.Type
			case *syntax.MacroItem:
				add(in.expandItemMacro(s.Mac, m))
			}
		}
	}
	add(it.Items)
	return im
}

// registerImpl resolves an impl's trait and self type and attaches it.
func (in *Interp) registerImpl(im *Impl) {
	if im.TraitPath != nil {
		t := in.resolvePathIn(im.TraitPath, nsType, im.Mod, nil)
		td, ok := t.(*TraitDef)
		if !ok {
			fail(im.TraitPath.Pos, "expected trait, found %s", describeEntity(t))
		}
		im.Trait = td
		td.Impls = append(td.Impls, im)
	}
	env := map[string]*Ty{}
	for _, p := range im.Params {
		env[p] = &Ty{K: TyParam, Name: p}
	}
	selfTy := in.resolveTyIn(im.SelfAST, im.Mod, env, nil)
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
	case selfTy.K == TyDyn:
		// impl dyn Trait { ... }: methods callable on any implementor.
		for _, tr := range selfTy.Traits {
			tr.dynImpls = append(tr.dynImpls, im)
		}
	default:
		in.g.blanketImpls = append(in.g.blanketImpls, im)
	}
	if im.Trait != nil && im.Trait.Name == "Drop" && im.Trait.Mod.Crate == in.g.std {
		in.g.anyDrop = true
		if im.SelfDef != nil {
			im.SelfDef.hasDrop = 1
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

// blockModule returns the scope holding items declared inside a block.
func (in *Interp) blockModule(b *syntax.BlockExpr, fr *Frame) *Module {
	if m, ok := in.g.blockMods[b]; ok {
		return m
	}
	var items []syntax.Item
	for _, s := range b.Stmts {
		if is, ok := s.(*syntax.ItemStmt); ok {
			items = append(items, is.Item)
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
	for _, im := range m.pendingImpls {
		in.registerImpl(im)
	}
	m.pendingImpls = nil
	return m
}

// ---------------------------------------------------------------------------
// cfg evaluation

func (in *Interp) cfgAttrs(attrs []syntax.Attr) bool {
	for _, a := range attrs {
		if a.Path == "cfg" {
			if v, _ := evalCfg(unwrapParens(a.Tokens)); !v {
				return false
			}
		}
	}
	return true
}

func unwrapParens(toks []syntax.Token) []syntax.Token {
	if len(toks) >= 2 && toks[0].Is("(") && toks[len(toks)-1].Is(")") {
		return toks[1 : len(toks)-1]
	}
	return toks
}

func evalCfg(toks []syntax.Token) (bool, int) {
	if len(toks) == 0 {
		return true, 0
	}
	name := toks[0].Text
	i := 1
	if i < len(toks) && toks[i].Is("(") {
		depth := 0
		end := i
		for j := i; j < len(toks); j++ {
			if toks[j].Is("(") {
				depth++
			} else if toks[j].Is(")") {
				depth--
				if depth == 0 {
					end = j
					break
				}
			}
		}
		inner := toks[i+1 : end]
		var args [][]syntax.Token
		start, d := 0, 0
		for j, t := range inner {
			switch {
			case t.Is("("):
				d++
			case t.Is(")"):
				d--
			case t.Is(",") && d == 0:
				args = append(args, inner[start:j])
				start = j + 1
			}
		}
		if start < len(inner) {
			args = append(args, inner[start:])
		}
		switch name {
		case "all":
			for _, a := range args {
				if v, _ := evalCfg(a); !v {
					return false, end + 1
				}
			}
			return true, end + 1
		case "any":
			for _, a := range args {
				if v, _ := evalCfg(a); v {
					return true, end + 1
				}
			}
			return false, end + 1
		case "not":
			if len(args) == 1 {
				v, _ := evalCfg(args[0])
				return !v, end + 1
			}
		}
		return false, end + 1
	}
	if i+1 < len(toks) && toks[i].Is("=") {
		val := toks[i+1].Val
		switch name {
		case "target_os":
			return val == "linux", i + 2
		case "target_family":
			return val == "unix", i + 2
		case "target_pointer_width":
			return val == "64", i + 2
		case "target_arch":
			return val == "x86_64", i + 2
		case "target_endian":
			return val == "little", i + 2
		case "panic":
			return val == "unwind", i + 2
		case "target_env":
			return val == "gnu", i + 2
		}
		return false, i + 2
	}
	switch name {
	case "unix", "debug_assertions", "target_has_atomic":
		return true, 1
	}
	return false, 1
}
