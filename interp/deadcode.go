package interp

import (
	"reflect"

	"github.com/TechDufus/go-rust/syntax"
)

// Item liveness for dead_code: an item of the crate's module tree is live
// when it is a root (`main`, items exported from the crate root through
// `pub` modules, items whose dead_code lint is allowed, `#[no_mangle]`/
// `#[used]`/`#[export_name]` items, extern blocks, macro definitions and
// item macros) or when live code mentions its name. A single-segment path
// names the items of the module it is written in when that module declares
// the name, else every item of the name; longer paths, method names and
// macro tokens name every item of their names, so a collision keeps items
// alive rather than reporting them. A trait impl counts as live code once
// its self type is live and its trait is live or not the crate's (or when
// it, or its trait, allows dead_code); a trait is live when live code names
// it or one of its items.

type deadItems struct {
	live    map[syntax.Item]bool
	tracked map[syntax.Item]bool
}

// dead reports whether it is a module-level item no live code reaches.
func (d *deadItems) dead(it syntax.Item) bool {
	return d != nil && d.tracked[it] && !d.live[it]
}

type dcRec struct {
	name   string
	mod    *syntax.ModItem // the module declaring it (nil: the crate root)
	item   syntax.Item     // nil for impls and other code
	root   bool
	fns    []string // a trait's item names
	self   string   // impl: last segment of the self type ("" when unknown)
	ofImpl string   // trait impl: the trait's name
	ext    bool     // trait impl of a trait the crate does not declare
	body   any      // what the record's code mentions
	done   bool
}

type dcKey struct {
	mod  *syntax.ModItem
	name string
}

type dcCollect struct {
	ck           *checker
	recs         []*dcRec
	declared     map[string]bool // trait names the crate declares
	allowedNames map[dcKey]bool  // traits and ADTs whose dead_code is allowed
	bail         bool
}

// liveItems computes item liveness for f, or nil when the analysis cannot
// see the whole crate (out-of-line modules).
func (ck *checker) liveItems(f *syntax.File) *deadItems {
	c := &dcCollect{ck: ck, declared: map[string]bool{}, allowedNames: map[dcKey]bool{}}
	c.items(f.Items, nil, true)
	if c.bail {
		return nil
	}
	byName := map[string][]*dcRec{}
	byKey := map[dcKey][]*dcRec{}
	byFn := map[string][]*dcRec{}
	var impls []*dcRec
	for _, r := range c.recs {
		if r.ofImpl != "" && !c.declared[r.ofImpl] {
			r.ext = true
		}
		// An allowed trait allows (and keeps live) its impls, an allowed
		// ADT its inherent impls' items.
		if r.ofImpl == "" && r.self != "" && c.allowedNames[dcKey{r.mod, r.self}] || r.ofImpl != "" && !r.ext && c.allowedNames[dcKey{r.mod, r.ofImpl}] {
			r.root = true
		}
		if r.name != "" {
			byName[r.name] = append(byName[r.name], r)
			byKey[dcKey{r.mod, r.name}] = append(byKey[dcKey{r.mod, r.name}], r)
		}
		for _, fn := range r.fns {
			byFn[fn] = append(byFn[fn], r)
		}
		if r.ofImpl != "" {
			impls = append(impls, r)
		}
	}
	var queue []*dcRec
	enqueue := func(r *dcRec) {
		if !r.done {
			r.done = true
			queue = append(queue, r)
		}
	}
	// named returns the items a name written in module mod (scoped: as a
	// single-segment path) refers to.
	named := func(name string, mod *syntax.ModItem, scoped bool) []*dcRec {
		if scoped {
			if rs := byKey[dcKey{mod, name}]; len(rs) > 0 {
				return rs
			}
		}
		return byName[name]
	}
	unscoped := map[string]bool{}
	mention := func(name string, mod *syntax.ModItem, scoped bool) {
		if !scoped {
			if unscoped[name] {
				return
			}
			unscoped[name] = true
		}
		for _, r := range named(name, mod, scoped) {
			enqueue(r)
		}
		for _, r := range byFn[name] {
			enqueue(r)
		}
	}
	liveIn := func(name string, mod *syntax.ModItem) bool {
		for _, r := range named(name, mod, true) {
			if r.done {
				return true
			}
		}
		return false
	}
	for _, r := range c.recs {
		if r.root {
			enqueue(r)
		}
	}
	for {
		for len(queue) > 0 {
			r := queue[0]
			queue = queue[1:]
			if r.ofImpl == "" && r.self != "" && r.item != nil {
				// `impl Alias { .. }`: a type alias naming the impl's self
				// type is used by the impl's live items.
				for _, a := range byKey[dcKey{r.mod, r.self}] {
					if _, ok := a.item.(*syntax.TypeAliasItem); ok {
						enqueue(a)
					}
				}
			}
			sc, un := mentionedNames(r.body)
			for _, n := range sc {
				mention(n, r.mod, true)
			}
			for _, n := range un {
				mention(n, r.mod, false)
			}
		}
		progress := false
		for _, r := range impls {
			if r.done || r.self != "" && !liveIn(r.self, r.mod) || !r.ext && !liveIn(r.ofImpl, r.mod) {
				continue
			}
			enqueue(r)
			progress = true
		}
		if !progress {
			break
		}
	}
	d := &deadItems{live: map[syntax.Item]bool{}, tracked: map[syntax.Item]bool{}}
	for _, r := range c.recs {
		if r.item != nil {
			d.tracked[r.item] = true
			if r.done {
				d.live[r.item] = true
			}
		}
	}
	return d
}

func (c *dcCollect) items(list []syntax.Item, mod *syntax.ModItem, exported bool) {
	for _, it := range list {
		attrs := itemAttrs(it)
		if !c.ck.in.cfgAttrs(attrs) {
			continue
		}
		c.ck.withLintAttrs(attrs, func() { c.item(it, attrs, mod, exported) })
	}
}

// item records one module-level item under its own lint attributes. An item
// whose dead_code lint is allowed is live, and so is what it reaches.
func (c *dcCollect) item(it syntax.Item, attrs []syntax.Attr, mod *syntax.ModItem, exported bool) {
	ck := c.ck
	allowed := !ck.lintDenied("dead_code")
	attrRoot := allowed || hasAttr(attrs, "no_mangle") || hasAttr(attrs, "export_name") || hasAttr(attrs, "used") || hasAttr(attrs, "test") || hasAttr(attrs, "bench")
	pub := func(v syntax.Vis) bool { return exported && v.Pub && v.Scope == "" }
	add := func(r *dcRec) {
		r.mod = mod
		c.recs = append(c.recs, r)
	}
	switch it := it.(type) {
	case *syntax.FnItem:
		add(&dcRec{name: it.Name, item: it, body: it, root: attrRoot || pub(it.Vis) || mod == nil && it.Name == "main" || it.Sig.ABI != ""})
	case *syntax.StructItem:
		if allowed {
			c.allowedNames[dcKey{mod, it.Name}] = true
		}
		add(&dcRec{name: it.Name, item: it, body: it, root: attrRoot || pub(it.Vis)})
	case *syntax.EnumItem:
		if allowed {
			c.allowedNames[dcKey{mod, it.Name}] = true
		}
		add(&dcRec{name: it.Name, item: it, body: it, root: attrRoot || pub(it.Vis)})
	case *syntax.ConstItem:
		add(&dcRec{name: it.Name, item: it, body: it, root: attrRoot || pub(it.Vis) || it.Name == "_"})
	case *syntax.StaticItem:
		add(&dcRec{name: it.Name, item: it, body: it, root: attrRoot || pub(it.Vis)})
	case *syntax.TypeAliasItem:
		add(&dcRec{name: it.Name, item: it, body: it, root: attrRoot || pub(it.Vis)})
	case *syntax.TraitItem:
		c.declared[it.Name] = true
		if allowed {
			c.allowedNames[dcKey{mod, it.Name}] = true
		}
		r := &dcRec{name: it.Name, item: it, body: it, root: attrRoot || pub(it.Vis)}
		for _, sub := range it.Items {
			switch s := sub.(type) {
			case *syntax.FnItem:
				r.fns = append(r.fns, s.Name)
			case *syntax.ConstItem:
				r.fns = append(r.fns, s.Name)
			case *syntax.TypeAliasItem:
				r.fns = append(r.fns, s.Name)
			}
		}
		add(r)
	case *syntax.ImplItem:
		self := selfName(it.SelfTy)
		if it.Trait == nil {
			for _, sub := range it.Items {
				sa := itemAttrs(sub)
				if !ck.in.cfgAttrs(sa) {
					continue
				}
				ck.withLintAttrs(sa, func() {
					subRoot := attrRoot || !ck.lintDenied("dead_code") || hasAttr(sa, "no_mangle") || hasAttr(sa, "export_name")
					switch s := sub.(type) {
					case *syntax.FnItem:
						add(&dcRec{name: s.Name, item: s, body: s, self: self, root: subRoot || exported && s.Vis.Pub && s.Vis.Scope == ""})
					case *syntax.ConstItem:
						add(&dcRec{name: s.Name, item: s, body: s, self: self, root: subRoot || exported && s.Vis.Pub && s.Vis.Scope == ""})
					default:
						add(&dcRec{body: s, root: true})
					}
				})
			}
			// The impl's generics are code of each method.
			add(&dcRec{body: []any{&it.Generics}, root: true})
			return
		}
		// The self type is code of a trait impl only when the impl is live
		// for another reason (otherwise it is already live).
		r := &dcRec{body: []any{it.Items, &it.Generics, it.SelfTy}, ofImpl: it.Trait.Segments[len(it.Trait.Segments)-1].Name, self: self, root: allowed}
		if len(it.Trait.Segments) > 1 || it.Trait.Global {
			r.ext = true // a path such as std::fmt::Display
		}
		add(r)
	case *syntax.ModItem:
		if !it.Inline {
			c.bail = true
			return
		}
		c.items(it.Items, it, exported && it.Vis.Pub && it.Vis.Scope == "")
	case *syntax.UseItem:
		if exported && it.Vis.Pub && it.Vis.Scope == "" {
			add(&dcRec{body: it, root: true}) // a re-export
		}
	default:
		// extern blocks, macro definitions and item macros
		add(&dcRec{body: it, root: true})
	}
}

// selfName is the name an impl's self type is declared under (`Foo` for
// `Foo<T>`, `&Foo`, `Box<Foo>`), or "" for any other type.
func selfName(t syntax.Type) string {
	for {
		switch x := t.(type) {
		case *syntax.RefType:
			t = x.Elem
			continue
		case *syntax.ParenType:
			t = x.Elem
			continue
		case *syntax.PathType:
			if x.Path.QSelf != nil || len(x.Path.Segments) == 0 {
				return ""
			}
			last := x.Path.Segments[len(x.Path.Segments)-1]
			if last.Name == "Box" && last.Args != nil && len(last.Args.Args) == 1 && last.Args.Args[0].Type != nil {
				t = last.Args.Args[0].Type
				continue
			}
			return last.Name
		}
		return ""
	}
}

// mentionedNames returns the names root's code mentions: single-segment
// paths (scoped), and other path segments, method names, identifier
// patterns, use trees and the identifiers of macro tokens (unscoped).
func mentionedNames(root any) (scoped, unscoped []string) {
	sc, un := map[string]bool{}, map[string]bool{}
	tokTy := reflect.TypeOf(syntax.Token{})
	pathTy := reflect.TypeOf(syntax.Path{})
	path := func(p *syntax.Path) {
		if p.QSelf == nil && !p.Global && len(p.Segments) == 1 {
			sc[p.Segments[0].Name] = true
			return
		}
		for _, s := range p.Segments {
			un[s.Name] = true
		}
	}
	var walk func(v reflect.Value)
	seen := map[uintptr]bool{}
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Pointer:
			if v.IsNil() || v.Type().Elem().PkgPath() != syntaxPkg || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			switch n := v.Interface().(type) {
			case *syntax.MethodCallExpr:
				un[n.Method] = true
			case *syntax.IdentPat:
				sc[n.Name] = true
			case *syntax.UseTree:
				for _, s := range n.Path {
					un[s] = true
				}
				if len(n.Children) == 0 && !n.Glob && len(n.Path) > 0 {
					un[n.Path[len(n.Path)-1]] = true
				}
			}
			walk(v.Elem())
		case reflect.Struct:
			switch v.Type() {
			case tokTy:
				if t := v.Interface().(syntax.Token); t.Kind == syntax.Ident {
					un[t.Text] = true
				}
				return
			case pathTy:
				p := v.Interface().(syntax.Path)
				path(&p)
			}
			if v.Type().PkgPath() != syntaxPkg {
				return
			}
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(root))
	for n := range sc {
		scoped = append(scoped, n)
	}
	for n := range un {
		unscoped = append(unscoped, n)
	}
	return scoped, unscoped
}
