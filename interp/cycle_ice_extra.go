package interp

import "github.com/TechDufus/go-rust/syntax"

// stdPrivateCtor reports E0423 for a call of a std tuple struct whose fields
// are private (`NonZero(1)`): its constructor is not visible outside std.
func (ck *checker) stdPrivateCtor(e *syntax.CallExpr, d *TypeDef) bool {
	if d.Mod == nil || d.Mod.Crate != ck.in.g.std || ck.mod == nil || ck.mod.Crate == ck.in.g.std {
		return false
	}
	private := false
	for _, f := range d.Fields {
		if f.Private {
			private = true
		}
	}
	if !private {
		return false
	}
	ck.errorf(startPos(e.Fn), "E0423", "cannot initialize a tuple struct which contains private fields")
	ck.privCtorCalls = append(ck.privCtorCalls, e)
	return true
}

// resolverCycle reproduces rustc's resolver query cycle (rust#151358, an
// ICE that aborts compilation with E0391 alone): building the E0423
// diagnostic for a std constructor with private fields looks up `Default`,
// which cycles when the crate declares a module-level trait of that name and
// the innermost block around the call contains a macro invocation.
func (ck *checker) resolverCycle(f *syntax.File) bool {
	if len(ck.privCtorCalls) == 0 || !declaresModuleTrait(f.Items, "Default") {
		return false
	}
	var blocks []*syntax.BlockExpr
	visitSyntax(f, func(n any) bool {
		if b, ok := n.(*syntax.BlockExpr); ok {
			blocks = append(blocks, b)
		}
		return true
	})
	for _, call := range ck.privCtorCalls {
		var around []*syntax.BlockExpr
		for _, b := range blocks {
			if syntaxContains(b, call) {
				around = append(around, b)
			}
		}
		// The innermost block contains none of the others.
		for _, b := range around {
			inner := true
			for _, o := range around {
				if o != b && syntaxContains(b, o) {
					inner = false
					break
				}
			}
			if inner && containsMacroCall(b) {
				return true
			}
		}
	}
	return false
}

// declaresModuleTrait reports whether items (or an inline module among them,
// recursively) declare a trait named name; traits local to fn bodies do not
// count.
func declaresModuleTrait(items []syntax.Item, name string) bool {
	for _, it := range items {
		switch x := it.(type) {
		case *syntax.TraitItem:
			if x.Name == name {
				return true
			}
		case *syntax.ModItem:
			if declaresModuleTrait(x.Items, name) {
				return true
			}
		}
	}
	return false
}

// syntaxContains reports whether target is a node inside root.
func syntaxContains(root any, target any) bool {
	found := false
	visitSyntax(root, func(n any) bool {
		if found {
			return false
		}
		if n == target {
			found = true
			return false
		}
		return true
	})
	return found
}

// containsMacroCall reports whether b contains a macro invocation (bang
// macro or a derive on a local item).
func containsMacroCall(b *syntax.BlockExpr) bool {
	found := false
	visitSyntax(b, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.MacroExpr, *syntax.MacroStmt, *syntax.BuiltinExpr:
			found = true
		case *syntax.ItemStmt:
			for _, a := range itemAttrs(x.Item) {
				if a.Path == "derive" {
					found = true
				}
			}
		}
		return !found
	})
	return found
}
