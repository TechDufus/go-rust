package interp

import (
	"sort"

	"github.com/TechDufus/go-rust/syntax"
)

// Duplicate definitions: two items of one scope (module, block, trait or
// extern block) with the same name in the same namespace (E0428), two
// variants of an enum with the same name (E0428), and two imports binding
// the same name in the same namespace of a module (E0252).

// itemNames returns the name an item defines and its namespaces (bit
// 1<<nsType, 1<<nsValue), or "" for items that define none here.
func itemNames(it syntax.Item) (string, uint8) {
	const ty, val = 1 << nsType, 1 << nsValue
	switch it := it.(type) {
	case *syntax.StructItem:
		if it.Kind == syntax.NamedFields || it.Union {
			return it.Name, ty
		}
		return it.Name, ty | val // unit and tuple structs also name a constructor
	case *syntax.EnumItem:
		return it.Name, ty
	case *syntax.TraitItem:
		return it.Name, ty
	case *syntax.TypeAliasItem:
		return it.Name, ty
	case *syntax.ModItem:
		return it.Name, ty
	case *syntax.FnItem:
		return it.Name, val
	case *syntax.ConstItem:
		if it.Name != "_" {
			return it.Name, val
		}
	case *syntax.StaticItem:
		return it.Name, val
	}
	return "", 0
}

// duplicateDefs reports E0428 over the item scopes of file f.
func (ck *checker) duplicateDefs(f *syntax.File) {
	ck.dupScope(f.Items)
	visitSyntax(f, func(n any) bool {
		switch n := n.(type) {
		case syntax.Item:
			if !ck.in.cfgAttrs(itemAttrs(n)) {
				return false // cfg-stripped: nothing under it exists
			}
			switch it := n.(type) {
			case *syntax.ModItem:
				ck.dupScope(it.Items)
			case *syntax.TraitItem:
				ck.dupScope(it.Items)
			case *syntax.EnumItem:
				seen := map[string]bool{}
				for _, v := range it.Variants {
					if !ck.in.cfgAttrs(v.Attrs) {
						continue
					}
					if seen[v.Name] {
						ck.errorf(v.Pos, "E0428", "the name `%s` is defined multiple times", v.Name)
					}
					seen[v.Name] = true
				}
			}
		case *syntax.BlockExpr:
			var items []syntax.Item
			for _, s := range n.Stmts {
				if is, ok := s.(*syntax.ItemStmt); ok {
					items = append(items, is.Item)
				}
			}
			ck.dupScope(items)
		}
		return true
	})
}

// dupScope reports the second and later items of one scope defining a
// name already defined there in the same namespace. Items of extern
// blocks belong to the enclosing scope.
func (ck *checker) dupScope(items []syntax.Item) {
	seen := map[string]uint8{}
	var visit func(list []syntax.Item)
	visit = func(list []syntax.Item) {
		for _, it := range list {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			if mi, ok := it.(*syntax.ModItem); ok && ck.in.g.cfgOffMods[mi] {
				continue
			}
			if eb, ok := it.(*syntax.ExternBlockItem); ok {
				visit(eb.Items)
				continue
			}
			name, ns := itemNames(it)
			if name == "" {
				continue
			}
			if seen[name]&ns != 0 {
				ck.errorf(itemPos(it), "E0428", "the name `%s` is defined multiple times", name)
			}
			seen[name] |= ns
		}
	}
	visit(items)
}

// itemPos is the start of an item (its visibility included).
func itemPos(it syntax.Item) syntax.Pos {
	switch it := it.(type) {
	case *syntax.StructItem:
		return it.Pos
	case *syntax.EnumItem:
		return it.Pos
	case *syntax.TraitItem:
		return it.Pos
	case *syntax.TypeAliasItem:
		return it.Pos
	case *syntax.ModItem:
		return it.Pos
	case *syntax.FnItem:
		return it.Pos
	case *syntax.ConstItem:
		return it.Pos
	case *syntax.StaticItem:
		return it.Pos
	}
	return syntax.Pos{}
}

// duplicateImports reports E0252 for two non-glob imports of one module
// binding the same name in the same namespace.
func (ck *checker) duplicateImports() {
	type key struct {
		mod  *Module
		name string
	}
	groups := map[key][]useRecord{}
	var keys []key
	for _, u := range ck.in.g.uses {
		if u.glob || u.rename == "_" || u.leaf.Line == 0 || len(u.path) == 0 || ck.badUses[u.leaf] {
			continue
		}
		name := u.path[len(u.path)-1]
		if u.rename != "" {
			name = u.rename
		}
		if name == "" || name[0] == '$' {
			continue
		}
		k := key{u.mod, name}
		if groups[k] == nil {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], u)
	}
	for _, k := range keys {
		us := groups[k]
		ck.importVsItem(us, k.mod, k.name)
		if len(us) < 2 {
			continue
		}
		sort.SliceStable(us, func(i, j int) bool {
			a, b := us[i].leaf, us[j].leaf
			return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
		})
		var taken uint8
		for _, u := range us {
			var ns uint8
			for _, n := range []int{nsType, nsValue} {
				var ent any
				ck.quiet(func() { ent = ck.in.resolveImport(&importRef{Path: u.path, From: u.mod}, n) })
				if ent != nil {
					ns |= 1 << n
				}
			}
			if ns == 0 {
				break // unresolved: E0432 territory, not judged
			}
			if taken&ns != 0 {
				ck.errorf(u.leaf, "E0252", "the name `%s` is defined multiple times", k.name)
				break
			}
			taken |= ns
		}
	}
}

// importVsItem reports E0255 at an item of module m named name when an
// import of m (us) binds the same name in the item's namespace.
func (ck *checker) importVsItem(us []useRecord, m *Module, name string) {
	for _, n := range []int{nsType, nsValue} {
		tab := m.Types
		if n == nsValue {
			tab = m.Values
		}
		pos, ok := declaredIn(tab[name], m)
		if !ok {
			continue
		}
		for _, u := range us {
			var ent any
			ck.quiet(func() { ent = ck.in.resolveImport(&importRef{Path: u.path, From: u.mod}, n) })
			if ent != nil && ent != tab[name] {
				ck.errorf(pos, "E0255", "the name `%s` is defined multiple times", name)
				return
			}
		}
	}
}

// declaredIn returns the position of ent when it is an item declared
// directly in module m.
func declaredIn(ent any, m *Module) (syntax.Pos, bool) {
	switch d := ent.(type) {
	case *FnDef:
		if d.Mod == m && d.Impl == nil && d.Trait == nil && d.Item != nil {
			return d.Item.Pos, true
		}
	case *TypeDef:
		if d.Mod == m && d.Item != nil {
			return itemPos(d.Item), true
		}
	case *TraitDef:
		if d.Mod == m && d.Item != nil {
			return d.Item.Pos, true
		}
	}
	return syntax.Pos{}, false
}
