package interp

import (
	"math"
	"reflect"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// checkLongtailExtra implements high-precision checks for long-tail rustc error
// codes across attributes, entry points, foreign items, reprs, enums, patterns,
// structs/tuples, ranges, labels, generics, traits/impls, unions, and calls.
func (ck *checker) checkLongtailExtra(f *syntax.File) {
	ck.ltCheckMainEntry(f)
	ck.ltCheckAttrsAndForbid(f)
	ck.ltCheckForeignItems(f)
	ck.ltCheckReprAndEnums(f)
	ck.ltCheckVariadicCalls(f)
	ck.ltCheckLabelsBreaksReturns(f)
	ck.ltCheckRangesAndOrPats(f)
	ck.ltCheckTraitMethodPats(f)
	ck.ltCheckStructsAndPatterns(f)
	ck.ltCheckRecursiveAlias(f)
	ck.ltCheckImplsAndTraits(f)
	ck.ltCheckGenericsSelfAndImplTrait(f)
	ck.ltCheckUnionsPackedConstAndMisc(f)
	ck.ltCheckLexExtra(f)
	ck.ltCheckDuplicatesAndImports(f)
	ck.ltCheckCallsCastsClosuresAndDrop(f)
}

// ---------------------------------------------------------------------------
// 1. Entry point (`main`) checks: E0752, E0131, E0646, E0580
// ---------------------------------------------------------------------------

func ltIsBinCrate(f *syntax.File) bool {
	if hasAttr(f.Attrs, "no_main") {
		return false
	}
	hasBin := false
	hasOther := false
	for _, a := range f.Attrs {
		if a.Path != "crate_type" {
			continue
		}
		_, _, _, val, isVal := attrForm(a.Tokens)
		if isVal && len(val) == 1 && val[0].Kind == syntax.Str {
			if val[0].Val == "bin" {
				hasBin = true
			} else {
				hasOther = true
			}
		}
	}
	if hasOther && !hasBin {
		return false
	}
	return true
}

func (ck *checker) ltCheckMainEntry(f *syntax.File) {
	if !ck.isBinCrate(f) || !ck.selfContainedFile() {
		return
	}
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok || fn.Name != "main" {
			continue
		}
		if !ck.in.cfgAttrs(fn.Attrs) || attrMacroOn(fn.Attrs) {
			continue
		}
		// Skip if #[start] or #[test] or #[bench] or #[proc_macro*] is present.
		if hasAttr(fn.Attrs, "test") || hasAttr(fn.Attrs, "bench") || hasAttr(fn.Attrs, "start") ||
			hasAttr(fn.Attrs, "proc_macro") || hasAttr(fn.Attrs, "proc_macro_attribute") || hasAttr(fn.Attrs, "proc_macro_derive") {
			continue
		}
		pos := fn.Sig.NamePos
		if pos.Line == 0 {
			pos = fn.Pos
		}
		if fn.Sig.Async {
			ck.errorf(pos, "E0752", "`main` function is not allowed to be `async`")
		}
		if len(fn.Sig.Generics.Params) > 0 {
			ck.errorf(pos, "E0131", "`main` function is not allowed to have generic parameters")
		}
		if len(fn.Sig.Generics.Where) > 0 {
			ck.errorf(pos, "E0646", "`main` function is not allowed to have a `where` clause")
		}
		if len(fn.Sig.Params) > 0 || fn.Sig.Variadic {
			ck.errorf(pos, "E0580", "`main` function has wrong type")
		} else if fn.Sig.Unsafe {
			ck.errorf(pos, "E0580", "`main` function has wrong type")
		} else if fn.Sig.Extern && fn.Sig.ABI != "Rust" {
			ck.errorf(pos, "E0580", "`main` function has wrong type")
		}
	}
}

// ---------------------------------------------------------------------------
// 2. Attributes, lints, forbid, tools, track_caller, no_mangle:
//    E0452, E0453, E0454, E0459, E0538, E0539, E0648, E0710, E0737, E0754
// ---------------------------------------------------------------------------

var ltKnownTools = map[string]bool{
	"clippy":     true,
	"rustdoc":    true,
	"rustc":      true,
	"rustfmt":    true,
	"miri":       true,
	"diagnostic": true,
}

var ltValidLinkKinds = map[string]bool{
	"dylib":           true,
	"static":          true,
	"framework":       true,
	"raw-dylib":       true,
	"static-nobundle": true,
	"link-arg":        true,
}

func (ck *checker) ltCheckAttrsAndForbid(f *syntax.File) {
	// Collect #![register_tool(...)]
	tools := map[string]bool{}
	for k, v := range ltKnownTools {
		tools[k] = v
	}
	for _, a := range f.Attrs {
		if a.Path == "register_tool" {
			_, list, isList, _, _ := attrForm(a.Tokens)
			if isList {
				for _, item := range list {
					if len(item) == 1 && item[0].Kind == syntax.Ident {
						tools[item[0].Text] = true
					}
				}
			}
		}
	}

	// Check cfg_attr on ALL nodes (even cfg-stripped ones, as rustc validates before stripping).
	attrSliceType := reflect.TypeOf([]syntax.Attr(nil))
	visitSyntax(f, func(n any) bool {
		v := reflect.ValueOf(n)
		for v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return true
		}
		for _, fname := range []string{"Attrs", "InnerAttrs"} {
			fv := v.FieldByName(fname)
			if !fv.IsValid() || fv.Type() != attrSliceType {
				continue
			}
			attrs := fv.Interface().([]syntax.Attr)
			for _, a := range attrs {
				if a.Path == "cfg_attr" {
					ck.ltCheckCfgAttr(a)
				}
			}
		}
		return true
	})

	// Walk kept nodes with scoped `forbid` tracking.
	forbidden := map[string]bool{}
	ck.ltCheckAttrSlice(f.Attrs, forbidden, tools)

	var walkItems func(items []syntax.Item, forb map[string]bool, externABI string)
	walkItems = func(items []syntax.Item, forb map[string]bool, externABI string) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			// Clone forbidden set for this item scope.
			localForb := copyStrBoolMap(forb)
			ck.ltCheckAttrSlice(attrs, localForb, tools)
			if m, ok := it.(*syntax.ModItem); ok && m.Inline {
				ck.ltCheckAttrSlice(m.InnerAttrs, localForb, tools)
			}

			// E0737: #[track_caller] with non-Rust ABI; E0754: #[no_mangle] non-ASCII.
			switch x := it.(type) {
			case *syntax.FnItem:
				ck.ltCheckFnAttrCodes(x, externABI)
				if x.Body != nil {
					ck.ltWalkBodyAttrs(x.Body, localForb, tools)
				}
			case *syntax.StaticItem:
				if hasAttr(x.Attrs, "no_mangle") && ltHasNonASCII(x.Name) {
					ck.errorf(x.Pos, "E0754", "`#[no_mangle]` requires ASCII identifier")
				}
				if x.Value != nil {
					ck.ltWalkBodyAttrs(x.Value, localForb, tools)
				}
			case *syntax.ConstItem:
				if x.Value != nil {
					ck.ltWalkBodyAttrs(x.Value, localForb, tools)
				}
			case *syntax.ModItem:
				if x.Inline {
					walkItems(x.Items, localForb, "")
				}
			case *syntax.ImplItem:
				walkItems(x.Items, localForb, "")
			case *syntax.TraitItem:
				walkItems(x.Items, localForb, "")
			case *syntax.ExternBlockItem:
				abi := x.ABI
				if abi == "" {
					abi = "C"
				}
				walkItems(x.Items, localForb, abi)
			case *syntax.EnumItem:
				for _, vr := range x.Variants {
					if ck.in.cfgAttrs(vr.Attrs) {
						vForb := copyStrBoolMap(localForb)
						ck.ltCheckAttrSlice(vr.Attrs, vForb, tools)
					}
				}
			case *syntax.StructItem:
				for _, fld := range x.Fields {
					if ck.in.cfgAttrs(fld.Attrs) {
						fForb := copyStrBoolMap(localForb)
						ck.ltCheckAttrSlice(fld.Attrs, fForb, tools)
					}
				}
			}
		}
	}
	walkItems(f.Items, forbidden, "")
}

func (ck *checker) ltWalkBodyAttrs(node any, forb map[string]bool, tools map[string]bool) {
	attrSliceType := reflect.TypeOf([]syntax.Attr(nil))
	visitSyntax(node, func(n any) bool {
		// Check nested FnItem / StaticItem for E0737 / E0754 too.
		switch x := n.(type) {
		case *syntax.FnItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			ck.ltCheckFnAttrCodes(x, "")
		case *syntax.StaticItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			if hasAttr(x.Attrs, "no_mangle") && ltHasNonASCII(x.Name) {
				ck.errorf(x.Pos, "E0754", "`#[no_mangle]` requires ASCII identifier")
			}
		}
		v := reflect.ValueOf(n)
		for v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return true
		}
		for _, fname := range []string{"Attrs", "InnerAttrs"} {
			fv := v.FieldByName(fname)
			if !fv.IsValid() || fv.Type() != attrSliceType {
				continue
			}
			attrs := fv.Interface().([]syntax.Attr)
			if !ck.in.cfgAttrs(attrs) {
				return false
			}
			localForb := copyStrBoolMap(forb)
			ck.ltCheckAttrSlice(attrs, localForb, tools)
		}
		return true
	})
}

func (ck *checker) ltCheckFnAttrCodes(fn *syntax.FnItem, externABI string) {
	if hasAttr(fn.Attrs, "no_mangle") && ltHasNonASCII(fn.Name) {
		pos := fn.Sig.NamePos
		if pos.Line == 0 {
			pos = fn.Pos
		}
		ck.errorf(pos, "E0754", "`#[no_mangle]` requires ASCII identifier")
	}
	if hasAttr(fn.Attrs, "track_caller") {
		abi := "Rust"
		if fn.Sig.Extern {
			abi = fn.Sig.ABI
			if abi == "" {
				abi = "C"
			}
		} else if externABI != "" {
			abi = externABI
		}
		if abi != "Rust" {
			pos := fn.Pos
			for _, a := range fn.Attrs {
				if a.Path == "track_caller" {
					pos = a.Pos
					break
				}
			}
			ck.errorf(pos, "E0737", "`#[track_caller]` can only be used with the Rust ABI")
		}
	}
}

func ltHasNonASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return true
		}
	}
	return false
}

func copyStrBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (ck *checker) ltCheckCfgAttr(a syntax.Attr) {
	_, list, isList, _, _ := attrForm(a.Tokens)
	if !isList {
		return
	}
	if len(list) < 2 {
		ck.errorf(attrNamePos(a), "E0539", "malformed `cfg_attr` attribute input")
		return
	}
	// Check predicate: list[0]. If it looks like `ident(...)`, ident must be all/any/not.
	pred := list[0]
	if len(pred) >= 3 && pred[0].Kind == syntax.Ident && pred[1].Is("(") {
		switch pred[0].Text {
		case "all", "any", "not":
		default:
			ck.errorf(pred[0].Pos, "E0539", "malformed `cfg_attr` attribute input")
		}
	}
}

func (ck *checker) ltCheckAttrSlice(attrs []syntax.Attr, forb map[string]bool, tools map[string]bool) {
	for _, a := range attrs {
		switch a.Path {
		case "export_name":
			_, _, _, val, isVal := attrForm(a.Tokens)
			if isVal && len(val) == 1 && val[0].Kind == syntax.Str {
				if val[0].Val == "" {
					ck.errorf(a.Pos, "E0648", "`export_name` may not be empty")
				} else if strings.ContainsRune(val[0].Val, '\x00') {
					ck.errorf(a.Pos, "E0648", "`export_name` may not contain null characters")
				}
			}
		case "link_name":
			_, _, _, val, isVal := attrForm(a.Tokens)
			if isVal && len(val) == 1 && val[0].Kind == syntax.Str {
				if val[0].Val == "" {
					ck.errorf(a.Pos, "E0454", "link name must not be empty")
				} else if strings.ContainsRune(val[0].Val, '\x00') {
					ck.errorf(a.Pos, "E0648", "link name may not contain null characters")
				}
			}
		case "link":
			ck.ltCheckLinkAttr(a)
		case "doc":
			ck.ltCheckDocAliasE0539(a)
		case "allow", "warn", "deny", "forbid", "expect":
			ck.ltCheckLintAttr(a, forb, tools)
		}
	}
}

func (ck *checker) ltCheckLinkAttr(a syntax.Attr) {
	_, list, isList, _, _ := attrForm(a.Tokens)
	if !isList {
		return
	}
	hasName := false
	seenKeys := map[string]bool{}
	for _, item := range list {
		if len(item) == 0 {
			continue
		}
		if item[0].Kind != syntax.Ident {
			continue
		}
		key := item[0].Text
		if len(item) == 3 && item[1].Is("=") && item[2].Kind == syntax.Str {
			if seenKeys[key] && key != "cfg" {
				ck.errorf(item[0].Pos, "E0538", "malformed `link` attribute input")
			}
			seenKeys[key] = true
			switch key {
			case "name":
				hasName = true
				s := item[2].Val
				if s == "" {
					ck.errorf(item[2].Pos, "E0454", "link name must not be empty")
				} else if strings.ContainsRune(s, '\x00') {
					ck.errorf(item[2].Pos, "E0648", "link name may not contain null characters")
				}
			case "wasm_import_module":
				hasName = true
			case "kind":
				if !ltValidLinkKinds[item[2].Val] {
					ck.errorf(item[2].Pos, "E0539", "malformed `link` attribute input")
				}
			case "modifiers":
				seenMods := map[string]bool{}
				for _, part := range strings.Split(item[2].Val, ",") {
					part = strings.TrimSpace(part)
					if part == "" {
						continue
					}
					modName := strings.TrimLeft(part, "+-")
					if seenMods[modName] {
						ck.errorf(item[2].Pos, "E0538", "multiple `%s` modifiers in a single `modifiers` argument", modName)
					}
					seenMods[modName] = true
				}
			}
		} else if key == "name" || key == "wasm_import_module" {
			hasName = true
		}
	}
	if !hasName && len(list) > 0 {
		ck.errorf(a.Pos, "E0459", "`#[link]` attribute requires a `name = \"string\"` argument")
	}
}

func (ck *checker) ltCheckDocAliasE0539(a syntax.Attr) {
	_, list, isList, _, _ := attrForm(a.Tokens)
	if !isList {
		return
	}
	for _, item := range list {
		if len(item) == 0 || !item[0].Is("alias") {
			continue
		}
		if len(item) >= 3 && item[1].Is("=") {
			if item[2].Kind != syntax.Str {
				ck.errorf(a.Pos, "E0539", "malformed `doc` attribute input")
			}
		} else if len(item) >= 3 && item[1].Is("(") && item[len(item)-1].Is(")") {
			inner := item[2 : len(item)-1]
			for _, sub := range splitTopCommas(inner) {
				if len(sub) == 0 {
					continue
				}
				if len(sub) != 1 || sub[0].Kind != syntax.Str {
					ck.errorf(a.Pos, "E0539", "malformed `doc` attribute input")
				}
			}
		}
	}
}

func (ck *checker) ltCheckLintAttr(a syntax.Attr, forb map[string]bool, tools map[string]bool) {
	word, list, isList, _, isVal := attrForm(a.Tokens)
	if word || isVal {
		ck.errorf(a.Pos, "E0452", "malformed `%s` attribute input", a.Path)
		return
	}
	if !isList {
		return
	}
	for _, item := range list {
		if len(item) == 0 {
			continue
		}
		// Literal directly inside lint attribute: #[allow("literal")], #[deny(1.0)]
		if isLit(item[0]) {
			ck.errorf(item[0].Pos, "E0452", "malformed `%s` attribute input", a.Path)
			continue
		}
		// Name-value inside lint attribute: only `reason = "..."` is allowed.
		if len(item) >= 2 && item[1].Is("=") {
			if !(len(item) == 3 && item[0].Is("reason") && item[2].Kind == syntax.Str) {
				ck.errorf(item[0].Pos, "E0452", "malformed `%s` attribute input", a.Path)
			}
			continue
		}
		// Path / ident lint name.
		if item[0].Kind != syntax.Ident {
			continue
		}
		// Scoped tool lint: `tool::lint`
		if len(item) >= 3 && item[1].Is("::") {
			toolName := item[0].Text
			if !tools[toolName] {
				path := toolName
				for j := 1; j+1 < len(item) && item[j].Is("::") && item[j+1].Kind == syntax.Ident; j += 2 {
					path += "::" + item[j+1].Text
				}
				ck.errorf(item[0].Pos, "E0710", "unknown tool name `%s` found in scoped lint: `%s`", toolName, path)
			}
			lintPath := ltJoinIdentPath(item)
			ck.ltTrackForbid(a.Path, lintPath, item[0].Pos, forb)
			continue
		}
		// Bare lint name (single ident).
		if len(item) == 1 {
			lintName := strings.ReplaceAll(item[0].Text, "-", "_")
			ck.ltTrackForbid(a.Path, lintName, item[0].Pos, forb)
		}
	}
}

func ltJoinIdentPath(toks []syntax.Token) string {
	var b strings.Builder
	for _, t := range toks {
		if t.Kind == syntax.Ident {
			b.WriteString(strings.ReplaceAll(t.Text, "-", "_"))
		} else {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

func (ck *checker) ltTrackForbid(level, lintName string, pos syntax.Pos, forb map[string]bool) {
	switch level {
	case "forbid":
		forb[lintName] = true
	case "allow", "warn", "expect":
		if forb[lintName] {
			ck.errorf(pos, "E0453", "%s(%s) incompatible with previous forbid", level, lintName)
		}
	}
}

// ---------------------------------------------------------------------------
// 3. Foreign items & variadic calls: E0044, E0045, E0130, E0060
// ---------------------------------------------------------------------------

var ltVariadicABIs = map[string]bool{
	"":              true,
	"C":             true,
	"C-unwind":      true,
	"cdecl":         true,
	"cdecl-unwind":  true,
	"aapcs":         true,
	"aapcs-unwind":  true,
	"sysv64":        true,
	"sysv64-unwind": true,
	"win64":         true,
	"win64-unwind":  true,
	"efiapi":        true,
	"system":        true,
	"system-unwind": true,
}

func (ck *checker) ltCheckForeignItems(f *syntax.File) {
	var walk func(items []syntax.Item)
	walk = func(items []syntax.Item) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					walk(x.Items)
				}
			case *syntax.ExternBlockItem:
				ck.ltCheckExternBlock(x)
			case *syntax.FnItem:
				if x.Body != nil {
					visitSyntax(x.Body, func(n any) bool {
						if eb, ok := n.(*syntax.ExternBlockItem); ok {
							if ck.in.cfgAttrs(eb.Attrs) {
								ck.ltCheckExternBlock(eb)
							}
							return false
						}
						return true
					})
				}
			}
		}
	}
	walk(f.Items)
}

func (ck *checker) ltCheckExternBlock(eb *syntax.ExternBlockItem) {
	for _, it := range eb.Items {
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		fn, ok := it.(*syntax.FnItem)
		if !ok {
			continue
		}
		// E0044: foreign items may not have type or const parameters.
		for _, gp := range fn.Sig.Generics.Params {
			if gp.Kind == syntax.TypeParam || gp.Kind == syntax.ConstParam {
				ck.errorf(fn.Pos, "E0044", "foreign items may not have type or const parameters")
				break
			}
		}
		// E0045: variadic foreign fn must have compatible ABI.
		if fn.Sig.Variadic && !ltVariadicABIs[eb.ABI] {
			ck.errorf(fn.Pos, "E0045", "C-variadic function must have a compatible calling convention")
		}
		// E0130: patterns aren't allowed in foreign function declarations.
		for _, p := range fn.Sig.Params {
			if !ck.in.cfgAttrs(p.Attrs) || p.Pat == nil {
				continue
			}
			switch pat := p.Pat.(type) {
			case *syntax.WildPat:
				// OK
			case *syntax.IdentPat:
				if pat.Mut || pat.ByRef || pat.Sub != nil {
					ck.errorf(pat.Pos, "E0130", "patterns aren't allowed in foreign function declarations")
				}
			default:
				ck.errorf(fn.Pos, "E0130", "patterns aren't allowed in foreign function declarations")
			}
		}
	}
}

func (ck *checker) ltCheckVariadicCalls(f *syntax.File) {
	// Collect unambiguously-named variadic functions in this file.
	type varFnInfo struct {
		minArgs int
		ambig   bool
	}
	varFns := map[string]*varFnInfo{}
	nonVarNames := map[string]bool{}
	var collect func(items []syntax.Item)
	collect = func(items []syntax.Item) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.FnItem:
				if x.Sig.Variadic || x.Sig.VarArgs != nil {
					if cur, ok := varFns[x.Name]; ok {
						if cur.minArgs != len(x.Sig.Params) {
							cur.ambig = true
						}
					} else {
						varFns[x.Name] = &varFnInfo{minArgs: len(x.Sig.Params)}
					}
				} else {
					nonVarNames[x.Name] = true
				}
			case *syntax.ExternBlockItem:
				collect(x.Items)
			case *syntax.ModItem:
				if x.Inline {
					collect(x.Items)
				}
			}
		}
	}
	collect(f.Items)
	if len(varFns) == 0 {
		return
	}
	// Walk expressions checking calls to unambiguous variadic functions.
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		ce, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		pe, ok := ce.Fn.(*syntax.PathExpr)
		if !ok || pe.Path == nil || pe.Path.QSelf != nil || len(pe.Path.Segments) != 1 {
			return true
		}
		name := pe.Path.Segments[0].Name
		info, ok := varFns[name]
		if !ok || info.ambig || nonVarNames[name] {
			return true
		}
		if len(ce.Args) < info.minArgs {
			ck.errorf(ce.Pos, "E0060", "this function takes at least %d argument(s) but %d were supplied", info.minArgs, len(ce.Args))
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 4. Repr & Enum checks: E0084, E0566, E0690, E0692, E0731, E0732, E0370
// ---------------------------------------------------------------------------

var ltIntReprs = map[string]bool{
	"i8": true, "u8": true, "i16": true, "u16": true,
	"i32": true, "u32": true, "i64": true, "u64": true,
	"i128": true, "u128": true, "isize": true, "usize": true,
}

type ltReprInfo struct {
	hasC           bool
	hasTransparent bool
	hasPacked      bool
	hasAlign       bool
	alignVal       int64
	hasRust        bool
	hasSimd        bool
	intReprs       []string
	firstPos       syntax.Pos
	firstHintPos   syntax.Pos
	transPos       syntax.Pos
}

func ltParseReprs(attrs []syntax.Attr) ltReprInfo {
	var info ltReprInfo
	seenInt := map[string]bool{}
	for _, a := range attrs {
		if a.Path != "repr" {
			continue
		}
		if info.firstPos.Line == 0 {
			info.firstPos = a.Pos
		}
		_, list, isList, _, _ := attrForm(a.Tokens)
		if !isList {
			continue
		}
		for _, item := range list {
			if len(item) == 0 || item[0].Kind != syntax.Ident {
				continue
			}
			if info.firstHintPos.Line == 0 {
				info.firstHintPos = item[0].Pos
			}
			hint := item[0].Text
			switch hint {
			case "C":
				info.hasC = true
			case "transparent":
				info.hasTransparent = true
				if info.transPos.Line == 0 {
					info.transPos = item[0].Pos
				}
			case "packed":
				info.hasPacked = true
			case "Rust":
				info.hasRust = true
			case "simd":
				info.hasSimd = true
			case "align":
				info.hasAlign = true
				if len(item) >= 4 && item[1].Is("(") && item[2].Kind == syntax.Int {
					if v, err := strconv.ParseInt(strings.ReplaceAll(item[2].Text, "_", ""), 0, 64); err == nil {
						if v > info.alignVal {
							info.alignVal = v
						}
					}
				}
			default:
				if ltIntReprs[hint] && !seenInt[hint] {
					seenInt[hint] = true
					info.intReprs = append(info.intReprs, hint)
				}
			}
		}
	}
	return info
}

func (ck *checker) ltCheckReprAndEnums(f *syntax.File) {
	// Collect local structs/enums/type-aliases for transparent non-1-ZST field analysis.
	structs := map[string]*syntax.StructItem{}
	typeAliases := map[string]syntax.Type{}
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.StructItem:
			if _, exists := structs[x.Name]; !exists {
				structs[x.Name] = x
			}
		case *syntax.TypeAliasItem:
			if x.Type != nil {
				if _, exists := typeAliases[x.Name]; !exists {
					typeAliases[x.Name] = x.Type
				}
			}
		}
		return true
	})

	// Check every struct and enum in the file (including inside functions/mods).
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.StructItem:
			ri := ltParseReprs(x.Attrs)
			if ri.hasTransparent {
				if ri.hasC || ri.hasPacked || ri.hasAlign || ri.hasRust || ri.hasSimd || len(ri.intReprs) > 0 {
					ck.errorf(ri.transPos, "E0692", "transparent %s cannot have other repr hints", ltStructWord(x.Union))
				}
				if !x.Union && len(x.Generics.Params) == 0 {
					nonTrivial := 0
					for _, fld := range x.Fields {
						if !ck.in.cfgAttrs(fld.Attrs) {
							continue
						}
						if ltDefinitelyNon1ZST(fld.Type, structs, typeAliases, 0) {
							nonTrivial++
						}
					}
					if nonTrivial > 1 {
						pos := x.NamePos
						if pos.Line == 0 {
							pos = x.Pos
						}
						ck.errorf(pos, "E0690", "transparent struct needs at most one non-trivial field, but has %d", nonTrivial)
					}
				}
			}
		case *syntax.EnumItem:
			ck.ltCheckEnum(x, structs, typeAliases)
		}
		return true
	})
}

func ltStructWord(isUnion bool) string {
	if isUnion {
		return "union"
	}
	return "struct"
}

// ltDefinitelyNon1ZST returns true only when we can prove type t is NOT a
// 1-aligned zero-sized type (for E0690 #[repr(transparent)]).
func ltDefinitelyNon1ZST(t syntax.Type, structs map[string]*syntax.StructItem, aliases map[string]syntax.Type, depth int) bool {
	if t == nil || depth > 12 {
		return false
	}
	switch x := unparenType(t).(type) {
	case *syntax.TupleType:
		for _, elem := range x.Elems {
			if ltDefinitelyNon1ZST(elem, structs, aliases, depth+1) {
				return true
			}
		}
		return false
	case *syntax.RefType, *syntax.PtrType, *syntax.FnPtrType, *syntax.SliceType, *syntax.DynTraitType:
		return true
	case *syntax.ArrayType:
		// [T; 0] is a 1-ZST iff align_of::<T>() == 1! If align_of::<T>() > 1, [T; 0] is NOT a 1-ZST.
		if n, ok := ltEvalSimpleUint(x.Len); ok && n == 0 {
			return ltDefinitelyAlignGt1(x.Elem, structs, aliases, depth+1)
		}
		return ltDefinitelyNon1ZST(x.Elem, structs, aliases, depth+1)
	case *syntax.PathType:
		if x.Path == nil || x.Path.QSelf != nil || len(x.Path.Segments) == 0 {
			return false
		}
		name := x.Path.Segments[len(x.Path.Segments)-1].Name
		switch name {
		case "bool", "char", "i8", "u8", "i16", "u16", "i32", "u32", "i64", "u64",
			"i128", "u128", "isize", "usize", "f32", "f64", "str", "String", "Vec", "Box":
			return true
		case "PhantomData":
			return false
		}
		if len(x.Path.Segments) == 1 {
			if target, ok := aliases[name]; ok {
				return ltDefinitelyNon1ZST(target, structs, aliases, depth+1)
			}
			if st, ok := structs[name]; ok && len(st.Generics.Params) == 0 {
				ri := ltParseReprs(st.Attrs)
				// #[repr(C)] or #[repr(align(>1))] is never treated as a 1-ZST by #[repr(transparent)]!
				if ri.hasC || (ri.hasAlign && ri.alignVal > 1) {
					return true
				}
				for _, fld := range st.Fields {
					if ltDefinitelyNon1ZST(fld.Type, structs, aliases, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

func ltDefinitelyAlignGt1(t syntax.Type, structs map[string]*syntax.StructItem, aliases map[string]syntax.Type, depth int) bool {
	if t == nil || depth > 12 {
		return false
	}
	switch x := unparenType(t).(type) {
	case *syntax.RefType, *syntax.PtrType, *syntax.FnPtrType:
		return true
	case *syntax.ArrayType:
		return ltDefinitelyAlignGt1(x.Elem, structs, aliases, depth+1)
	case *syntax.TupleType:
		for _, elem := range x.Elems {
			if ltDefinitelyAlignGt1(elem, structs, aliases, depth+1) {
				return true
			}
		}
	case *syntax.PathType:
		if x.Path == nil || x.Path.QSelf != nil || len(x.Path.Segments) == 0 {
			return false
		}
		name := x.Path.Segments[len(x.Path.Segments)-1].Name
		switch name {
		case "char", "i16", "u16", "i32", "u32", "i64", "u64", "i128", "u128", "isize", "usize", "f32", "f64":
			return true
		}
		if len(x.Path.Segments) == 1 {
			if target, ok := aliases[name]; ok {
				return ltDefinitelyAlignGt1(target, structs, aliases, depth+1)
			}
			if st, ok := structs[name]; ok && len(st.Generics.Params) == 0 {
				ri := ltParseReprs(st.Attrs)
				if ri.hasAlign && ri.alignVal > 1 {
					return true
				}
				if !ri.hasPacked {
					for _, fld := range st.Fields {
						if ltDefinitelyAlignGt1(fld.Type, structs, aliases, depth+1) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func ltEvalSimpleUint(e syntax.Expr) (uint64, bool) {
	if e == nil {
		return 0, false
	}
	if lit, ok := e.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.UOK {
		return lit.U, true
	}
	return 0, false
}

func (ck *checker) ltCheckEnum(e *syntax.EnumItem, structs map[string]*syntax.StructItem, aliases map[string]syntax.Type) {
	ri := ltParseReprs(e.Attrs)
	var kept []syntax.Variant
	for _, v := range e.Variants {
		if ck.in.cfgAttrs(v.Attrs) {
			kept = append(kept, v)
		}
	}

	// E0084: unsupported representation for zero-variant enum.
	if len(kept) == 0 {
		if ri.hasC || ri.hasTransparent || len(ri.intReprs) > 0 {
			pos := ri.firstHintPos
			if pos.Line == 0 {
				pos = ri.firstPos
			}
			ck.errorf(pos, "E0084", "unsupported representation for zero-variant enum")
		}
	}

	// E0692 & E0731: #[repr(transparent)] on enum.
	if ri.hasTransparent {
		if ri.hasC || ri.hasPacked || ri.hasAlign || ri.hasRust || ri.hasSimd || len(ri.intReprs) > 0 {
			ck.errorf(ri.transPos, "E0692", "transparent enum cannot have other repr hints")
		}
		if len(kept) != 1 {
			ck.errorf(e.Pos, "E0731", "transparent enum needs exactly one variant, but has %d", len(kept))
		} else if len(e.Generics.Params) == 0 {
			nonTrivial := 0
			for _, fld := range kept[0].Fields {
				if !ck.in.cfgAttrs(fld.Attrs) {
					continue
				}
				if ltDefinitelyNon1ZST(fld.Type, structs, aliases, 0) {
					nonTrivial++
				}
			}
			if nonTrivial > 1 {
				ck.errorf(e.Pos, "E0690", "transparent enum needs at most one non-trivial field, but has %d", nonTrivial)
			}
		}
	}

	hasNonUnit := false
	hasExplicitDisc := false
	for _, v := range kept {
		if v.Kind != syntax.UnitStruct {
			hasNonUnit = true
		}
		if v.Discriminant != nil {
			hasExplicitDisc = true
		}
	}

	// E0566: conflicting representation hints on enum.
	if len(ri.intReprs) > 1 {
		pos := ri.firstHintPos
		if pos.Line == 0 {
			pos = ri.firstPos
		}
		ck.errorf(pos, "E0566", "conflicting representation hints")
	} else if ri.hasC && len(ri.intReprs) > 0 && len(kept) > 0 && !hasNonUnit {
		pos := ri.firstHintPos
		if pos.Line == 0 {
			pos = ri.firstPos
		}
		ck.errorf(pos, "E0566", "conflicting representation hints")
	}

	// E0732: explicit discriminant on enum with non-unit variants requires #[repr(inttype)].
	if hasNonUnit && hasExplicitDisc && len(ri.intReprs) == 0 {
		ck.errorf(e.Pos, "E0732", "`#[repr(inttype)]` must be specified for enums with explicit discriminants and non-unit variants")
	}

	// E0370: enum discriminant overflow.
	if len(kept) > 0 && len(ri.intReprs) <= 1 {
		reprTy := "isize"
		if len(ri.intReprs) == 1 {
			reprTy = ri.intReprs[0]
		} else if ri.hasC {
			reprTy = "" // platform-dependent C enum size
		}
		if reprTy != "" {
			ck.ltCheckDiscriminantOverflow(kept, reprTy)
		}
	}
}

func ltIntBounds(ty string) (signed bool, minS, maxS int64, maxU uint64, ok bool) {
	switch ty {
	case "i8":
		return true, math.MinInt8, math.MaxInt8, 0, true
	case "i16":
		return true, math.MinInt16, math.MaxInt16, 0, true
	case "i32":
		return true, math.MinInt32, math.MaxInt32, 0, true
	case "i64", "isize":
		return true, math.MinInt64, math.MaxInt64, 0, true
	case "u8":
		return false, 0, 0, math.MaxUint8, true
	case "u16":
		return false, 0, 0, math.MaxUint16, true
	case "u32":
		return false, 0, 0, math.MaxUint32, true
	case "u64", "usize":
		return false, 0, 0, math.MaxUint64, true
	}
	return false, 0, 0, 0, false
}

func (ck *checker) ltCheckDiscriminantOverflow(variants []syntax.Variant, reprTy string) {
	signed, _, maxS, maxU, ok := ltIntBounds(reprTy)
	if !ok {
		return
	}
	if signed {
		var cur int64
		known := true
		for i, v := range variants {
			if v.Discriminant != nil {
				val, ok := ltEvalSignedDisc(v.Discriminant)
				if !ok {
					known = false
					continue
				}
				cur = val
				known = true
			} else if i == 0 {
				cur = 0
				known = true
			} else if known {
				if cur == maxS {
					ck.errorf(v.Pos, "E0370", "enum discriminant overflowed")
					known = false
					continue
				}
				cur++
			}
		}
	} else {
		var cur uint64
		known := true
		for i, v := range variants {
			if v.Discriminant != nil {
				val, ok := ltEvalUnsignedDisc(v.Discriminant)
				if !ok {
					known = false
					continue
				}
				cur = val
				known = true
			} else if i == 0 {
				cur = 0
				known = true
			} else if known {
				if cur == maxU {
					ck.errorf(v.Pos, "E0370", "enum discriminant overflowed")
					known = false
					continue
				}
				cur++
			}
		}
	}
}

func ltEvalSignedDisc(e syntax.Expr) (int64, bool) {
	if e == nil {
		return 0, false
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ltEvalSignedDisc(x.X)
	case *syntax.LitExpr:
		if x.Kind == syntax.LitInt && x.UOK && x.U <= math.MaxInt64 {
			return int64(x.U), true
		}
	case *syntax.UnaryExpr:
		if x.Op == "-" {
			if v, ok := ltEvalSignedDisc(x.X); ok {
				return -v, true
			}
		}
	case *syntax.BinaryExpr:
		l, lok := ltEvalSignedDisc(x.L)
		r, rok := ltEvalSignedDisc(x.R)
		if !lok || !rok {
			return 0, false
		}
		switch x.Op {
		case "+":
			return l + r, true
		case "-":
			return l - r, true
		case "*":
			return l * r, true
		case "<<":
			if r >= 0 && r < 63 {
				return l << uint(r), true
			}
		case ">>":
			if r >= 0 && r < 63 {
				return l >> uint(r), true
			}
		}
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) == 2 && x.Path.Segments[1].Name == "MAX" {
			signed, _, maxS, _, ok := ltIntBounds(x.Path.Segments[0].Name)
			if ok && signed {
				return maxS, true
			}
		}
		if x.Path != nil && len(x.Path.Segments) == 2 && x.Path.Segments[1].Name == "MIN" {
			signed, minS, _, _, ok := ltIntBounds(x.Path.Segments[0].Name)
			if ok && signed {
				return minS, true
			}
		}
	}
	return 0, false
}

func ltEvalUnsignedDisc(e syntax.Expr) (uint64, bool) {
	if e == nil {
		return 0, false
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ltEvalUnsignedDisc(x.X)
	case *syntax.LitExpr:
		if x.Kind == syntax.LitInt && x.UOK {
			return x.U, true
		}
	case *syntax.BinaryExpr:
		l, lok := ltEvalUnsignedDisc(x.L)
		r, rok := ltEvalUnsignedDisc(x.R)
		if !lok || !rok {
			return 0, false
		}
		switch x.Op {
		case "+":
			return l + r, true
		case "-":
			if l >= r {
				return l - r, true
			}
		case "*":
			return l * r, true
		case "<<":
			if r < 64 {
				return l << r, true
			}
		case ">>":
			if r < 64 {
				return l >> r, true
			}
		}
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) == 2 && x.Path.Segments[1].Name == "MAX" {
			signed, _, _, maxU, ok := ltIntBounds(x.Path.Segments[0].Name)
			if ok && !signed {
				return maxU, true
			}
		}
		if x.Path != nil && len(x.Path.Segments) == 2 && x.Path.Segments[1].Name == "MIN" {
			signed, _, _, _, ok := ltIntBounds(x.Path.Segments[0].Name)
			if ok && !signed {
				return 0, true
			}
		}
	}
	return 0, false
}

func ltStripIntSuffix(s string) string {
	for _, suf := range []string{"usize", "isize", "u128", "i128", "u64", "i64", "u32", "i32", "u16", "i16", "u8", "i8"} {
		if strings.HasSuffix(s, suf) {
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
	return strings.ReplaceAll(s, "_", "")
}

// ---------------------------------------------------------------------------
// 5. Labels, breaks, continues, and diverging returns:
//    E0695, E0696, E0571, E0069
// ---------------------------------------------------------------------------

type ltLoopFrame struct {
	kind  string // "loop", "while", "for", "block"
	label string
}

func (ck *checker) ltCheckLabelsBreaksReturns(f *syntax.File) {
	var walkItems func(items []syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.FnItem:
				if x.Body != nil {
					isNever := false
					if x.Sig.Ret != nil {
						_, isNever = unparenType(x.Sig.Ret).(*syntax.NeverType)
					}
					ck.ltWalkCtrlExpr(x.Body, nil, isNever)
				}
			case *syntax.ConstItem:
				if x.Value != nil {
					ck.ltWalkCtrlExpr(x.Value, nil, false)
				}
			case *syntax.StaticItem:
				if x.Value != nil {
					ck.ltWalkCtrlExpr(x.Value, nil, false)
				}
			case *syntax.ModItem:
				if x.Inline {
					walkItems(x.Items)
				}
			case *syntax.ImplItem:
				walkItems(x.Items)
			case *syntax.TraitItem:
				walkItems(x.Items)
			}
		}
	}
	walkItems(f.Items)
}

func (ck *checker) ltWalkCtrlExpr(e syntax.Expr, stack []ltLoopFrame, fnReturnsNever bool) {
	if e == nil {
		return
	}
	switch x := e.(type) {
	case *syntax.BlockExpr:
		nextStack := stack
		nextNever := fnReturnsNever
		if x.Const || x.Async {
			nextStack = nil
			nextNever = false
		}
		if x.Label != "" {
			nextStack = append(nextStack, ltLoopFrame{kind: "block", label: x.Label})
		}
		for _, st := range x.Stmts {
			ck.ltWalkCtrlStmt(st, nextStack, nextNever)
		}
	case *syntax.LoopExpr:
		nextStack := append(stack, ltLoopFrame{kind: "loop", label: x.Label})
		ck.ltWalkCtrlExpr(x.Body, nextStack, fnReturnsNever)
	case *syntax.WhileExpr:
		ck.ltWalkCtrlExpr(x.Cond, stack, fnReturnsNever)
		nextStack := append(stack, ltLoopFrame{kind: "while", label: x.Label})
		ck.ltWalkCtrlExpr(x.Body, nextStack, fnReturnsNever)
	case *syntax.ForExpr:
		ck.ltWalkCtrlExpr(x.Iter, stack, fnReturnsNever)
		nextStack := append(stack, ltLoopFrame{kind: "for", label: x.Label})
		ck.ltWalkCtrlExpr(x.Body, nextStack, fnReturnsNever)
	case *syntax.ClosureExpr:
		// Closure starts a fresh loop/return context.
		ck.ltWalkCtrlExpr(x.Body, nil, false)
	case *syntax.BreakExpr:
		if x.X != nil {
			ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
		}
		if x.Label == "" {
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				if top.kind == "block" {
					ck.errorf(x.Pos, "E0695", "unlabeled `break` inside of a labeled block")
				} else if x.X != nil && (top.kind == "while" || top.kind == "for") {
					ck.errorf(x.Pos, "E0571", "`break` with value from a `%s` loop", top.kind)
				}
			}
		} else {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].label == x.Label {
					if x.X != nil && (stack[i].kind == "while" || stack[i].kind == "for") {
						ck.errorf(x.Pos, "E0571", "`break` with value from a `%s` loop", stack[i].kind)
					}
					break
				}
			}
		}
	case *syntax.ContinueExpr:
		if x.Label == "" {
			if len(stack) > 0 && stack[len(stack)-1].kind == "block" {
				ck.errorf(x.Pos, "E0695", "unlabeled `continue` inside of a labeled block")
			}
		} else {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].label == x.Label {
					if stack[i].kind == "block" {
						ck.errorf(x.Pos, "E0696", "`continue` pointing to a labeled block")
					}
					break
				}
			}
		}
	case *syntax.ReturnExpr:
		if x.X != nil {
			ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
		} else if fnReturnsNever {
			ck.errorf(x.Pos, "E0069", "`return;` in a function whose return type is not `()`")
		}
	case *syntax.IfExpr:
		ck.ltWalkCtrlExpr(x.Cond, stack, fnReturnsNever)
		ck.ltWalkCtrlExpr(x.Then, stack, fnReturnsNever)
		ck.ltWalkCtrlExpr(x.Else, stack, fnReturnsNever)
	case *syntax.LetExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
	case *syntax.MatchExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
		for _, arm := range x.Arms {
			if !ck.in.cfgAttrs(arm.Attrs) {
				continue
			}
			ck.ltWalkCtrlExpr(arm.Guard, stack, fnReturnsNever)
			ck.ltWalkCtrlExpr(arm.Body, stack, fnReturnsNever)
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			ck.ltWalkCtrlExpr(el, stack, fnReturnsNever)
		}
	case *syntax.ArrayRepeatExpr:
		ck.ltWalkCtrlExpr(x.Elem, stack, fnReturnsNever)
		// Array repeat length is a const expression (fresh loop/return scope).
		ck.ltWalkCtrlExpr(x.Len, nil, false)
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			ck.ltWalkCtrlExpr(el, stack, fnReturnsNever)
		}
	case *syntax.ParenExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
	case *syntax.UnaryExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
	case *syntax.RefExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
	case *syntax.BinaryExpr:
		ck.ltWalkCtrlExpr(x.L, stack, fnReturnsNever)
		ck.ltWalkCtrlExpr(x.R, stack, fnReturnsNever)
	case *syntax.AssignExpr:
		ck.ltWalkCtrlExpr(x.L, stack, fnReturnsNever)
		ck.ltWalkCtrlExpr(x.R, stack, fnReturnsNever)
	case *syntax.CastExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
	case *syntax.CallExpr:
		ck.ltWalkCtrlExpr(x.Fn, stack, fnReturnsNever)
		for _, a := range x.Args {
			ck.ltWalkCtrlExpr(a, stack, fnReturnsNever)
		}
	case *syntax.MethodCallExpr:
		ck.ltWalkCtrlExpr(x.Recv, stack, fnReturnsNever)
		for _, a := range x.Args {
			ck.ltWalkCtrlExpr(a, stack, fnReturnsNever)
		}
	case *syntax.FieldExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
	case *syntax.IndexExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
		ck.ltWalkCtrlExpr(x.Index, stack, fnReturnsNever)
	case *syntax.TryExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
	case *syntax.AwaitExpr:
		ck.ltWalkCtrlExpr(x.X, stack, fnReturnsNever)
	case *syntax.RangeExpr:
		ck.ltWalkCtrlExpr(x.Lo, stack, fnReturnsNever)
		ck.ltWalkCtrlExpr(x.Hi, stack, fnReturnsNever)
	case *syntax.StructExpr:
		for _, f := range x.Fields {
			ck.ltWalkCtrlExpr(f.Value, stack, fnReturnsNever)
		}
		ck.ltWalkCtrlExpr(x.Base, stack, fnReturnsNever)
	}
}

func (ck *checker) ltWalkCtrlStmt(st syntax.Stmt, stack []ltLoopFrame, fnReturnsNever bool) {
	switch s := st.(type) {
	case *syntax.LetStmt:
		if !ck.in.cfgAttrs(s.Attrs) {
			return
		}
		ck.ltWalkCtrlExpr(s.Init, stack, fnReturnsNever)
		if s.Else != nil {
			ck.ltWalkCtrlExpr(s.Else, stack, fnReturnsNever)
		}
	case *syntax.ExprStmt:
		if !ck.in.cfgAttrs(s.Attrs) {
			return
		}
		ck.ltWalkCtrlExpr(s.Expr, stack, fnReturnsNever)
	case *syntax.ItemStmt:
		if s.Item == nil || !ck.in.cfgAttrs(itemAttrs(s.Item)) {
			return
		}
		switch it := s.Item.(type) {
		case *syntax.FnItem:
			if it.Body != nil {
				isNever := false
				if it.Sig.Ret != nil {
					_, isNever = unparenType(it.Sig.Ret).(*syntax.NeverType)
				}
				ck.ltWalkCtrlExpr(it.Body, nil, isNever)
			}
		case *syntax.ConstItem:
			ck.ltWalkCtrlExpr(it.Value, nil, false)
		case *syntax.StaticItem:
			ck.ltWalkCtrlExpr(it.Value, nil, false)
		case *syntax.ImplItem:
			for _, sub := range it.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) && fn.Body != nil {
					isNever := false
					if fn.Sig.Ret != nil {
						_, isNever = unparenType(fn.Sig.Ret).(*syntax.NeverType)
					}
					ck.ltWalkCtrlExpr(fn.Body, nil, isNever)
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 6. Range patterns & Or-pattern binding consistency: E0030, E0579, E0409
// ---------------------------------------------------------------------------

func (ck *checker) ltCheckRangesAndOrPats(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.RangePat:
			if x.Lo != nil && x.Hi != nil {
				ck.ltCheckRangePatBounds(x)
			}
		case *syntax.OrPat:
			ck.ltCheckOrPatModes(x)
		}
		return true
	})
}

func (ck *checker) ltCheckRangePatBounds(rp *syntax.RangePat) {
	pos := exprPos(rp.Lo)
	// Try char literals.
	if lo, ok := ltEvalCharLit(rp.Lo); ok {
		if hi, ok := ltEvalCharLit(rp.Hi); ok {
			if rp.Inclusive && lo > hi {
				ck.errorf(pos, "E0030", "lower bound for range pattern must be less than or equal to upper bound")
			} else if !rp.Inclusive && lo >= hi {
				ck.errorf(pos, "E0579", "lower bound for range pattern must be less than upper bound")
			}
			return
		}
	}
	// Try signed integers (handles negative literals too).
	loS, loSOK := ltEvalSignedDisc(rp.Lo)
	hiS, hiSOK := ltEvalSignedDisc(rp.Hi)
	if loSOK && hiSOK {
		if rp.Inclusive && loS > hiS {
			ck.errorf(pos, "E0030", "lower bound for range pattern must be less than or equal to upper bound")
		} else if !rp.Inclusive && loS >= hiS {
			ck.errorf(pos, "E0579", "lower bound for range pattern must be less than upper bound")
		}
		return
	}
	// Try unsigned integers (handles u64::MAX / 0xFFFF_FFFF_FFFF_FFFF).
	loU, loUOK := ltEvalUnsignedDisc(rp.Lo)
	hiU, hiUOK := ltEvalUnsignedDisc(rp.Hi)
	if loUOK && hiUOK {
		if rp.Inclusive && loU > hiU {
			ck.errorf(pos, "E0030", "lower bound for range pattern must be less than or equal to upper bound")
		} else if !rp.Inclusive && loU >= hiU {
			ck.errorf(pos, "E0579", "lower bound for range pattern must be less than upper bound")
		}
	}
}

func ltEvalCharLit(e syntax.Expr) (rune, bool) {
	if lit, ok := e.(*syntax.LitExpr); ok && lit.Kind == syntax.LitChar {
		rs := []rune(lit.Val)
		if len(rs) == 1 {
			return rs[0], true
		}
	}
	return 0, false
}

func exprPos(e syntax.Expr) syntax.Pos {
	if e == nil {
		return syntax.Pos{}
	}
	return e.ExprPos()
}

type ltBindMode uint8

const (
	ltModeVal ltBindMode = iota
	ltModeMutVal
	ltModeRef
	ltModeRefMut
)

type ltBindRec struct {
	mode ltBindMode
	pos  syntax.Pos
}

func (ck *checker) ltCheckOrPatModes(op *syntax.OrPat) {
	if len(op.Alts) < 2 {
		return
	}
	altMaps := make([]map[string]ltBindRec, len(op.Alts))
	for i, alt := range op.Alts {
		m := map[string]ltBindRec{}
		ltCollectPatBindModes(alt, m)
		altMaps[i] = m
	}
	first := altMaps[0]
	for name, rec0 := range first {
		for i := 1; i < len(altMaps); i++ {
			if recI, ok := altMaps[i][name]; ok && recI.mode != rec0.mode {
				ck.errorf(recI.pos, "E0409", "variable `%s` is bound inconsistently across alternatives separated by `|`", name)
				break
			}
		}
	}
}

func ltCollectPatBindModes(p syntax.Pat, out map[string]ltBindRec) {
	if p == nil {
		return
	}
	switch x := p.(type) {
	case *syntax.IdentPat:
		if x.Name != "_" {
			m := ltModeVal
			switch {
			case x.ByRef && x.Mut:
				m = ltModeRefMut
			case x.ByRef:
				m = ltModeRef
			case x.Mut:
				m = ltModeMutVal
			}
			if _, exists := out[x.Name]; !exists {
				out[x.Name] = ltBindRec{mode: m, pos: x.Pos}
			}
		}
		ltCollectPatBindModes(x.Sub, out)
	case *syntax.RefPat:
		ltCollectPatBindModes(x.Elem, out)
	case *syntax.BoxPat:
		ltCollectPatBindModes(x.Elem, out)
	case *syntax.ParenPat:
		ltCollectPatBindModes(x.Elem, out)
	case *syntax.TuplePat:
		for _, el := range x.Elems {
			ltCollectPatBindModes(el, out)
		}
	case *syntax.SlicePat:
		for _, el := range x.Elems {
			ltCollectPatBindModes(el, out)
		}
	case *syntax.TupleStructPat:
		for _, el := range x.Elems {
			ltCollectPatBindModes(el, out)
		}
	case *syntax.StructPat:
		for _, f := range x.Fields {
			ltCollectPatBindModes(f.Pat, out)
		}
	case *syntax.OrPat:
		// Collect from first alternative (nested OrPat is checked on its own visit).
		if len(x.Alts) > 0 {
			ltCollectPatBindModes(x.Alts[0], out)
		}
	}
}

// ---------------------------------------------------------------------------
// 7. Trait method patterns: E0642
// ---------------------------------------------------------------------------

func (ck *checker) ltCheckTraitMethodPats(f *syntax.File) {
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		tr, ok := n.(*syntax.TraitItem)
		if !ok {
			return true
		}
		ck.withLintAttrs(tr.Attrs, func() {
			for _, it := range tr.Items {
				fn, ok := it.(*syntax.FnItem)
				if !ok || !ck.in.cfgAttrs(fn.Attrs) {
					continue
				}
				ck.withLintAttrs(fn.Attrs, func() {
					for _, p := range fn.Sig.Params {
						if !ck.in.cfgAttrs(p.Attrs) || p.Pat == nil {
							continue
						}
						if fn.Body == nil {
							switch pat := p.Pat.(type) {
							case *syntax.WildPat:
								// OK
							case *syntax.IdentPat:
								if pat.Mut || pat.ByRef || pat.Sub != nil {
									if ck.in.g.edition >= syntax.Edition2018 || ck.lintDenied("patterns_in_fns_without_body", p.Attrs) {
										ck.errorf(pat.Pos, "E0642", "patterns aren't allowed in functions without bodies")
									}
								}
							case *syntax.RefPat:
								if ck.in.g.edition >= syntax.Edition2018 || ck.lintDenied("patterns_in_fns_without_body", p.Attrs) {
									ck.errorf(pat.Pos, "E0642", "patterns aren't allowed in functions without bodies")
								}
							default:
								ck.errorf(fn.Pos, "E0642", "patterns aren't allowed in functions without bodies")
							}
						} else if ck.in.g.edition == syntax.Edition2015 {
							// In edition 2015, tuple/struct/slice patterns in trait methods with bodies are E0642
							// (while ident, _, mut ident, &ident, &&ident are allowed).
							if ltIsDisallowed2015TraitPat(p.Pat) {
								ck.errorf(fn.Pos, "E0642", "patterns aren't allowed in methods without bodies")
							}
						}
					}
				})
			}
		})
		return true
	})
}

func ltIsDisallowed2015TraitPat(p syntax.Pat) bool {
	for {
		switch x := p.(type) {
		case *syntax.ParenPat:
			p = x.Elem
		case *syntax.RefPat:
			p = x.Elem
		case *syntax.WildPat:
			return false
		case *syntax.IdentPat:
			return x.Sub != nil
		default:
			return true
		}
	}
}

// ---------------------------------------------------------------------------
// 8. Structs, Enums, Patterns, Arrays & Resolution:
//    E0023, E0025, E0026, E0027, E0062, E0071, E0158, E0170, E0436,
//    E0527, E0528, E0530, E0531, E0532, E0533, E0574, E0730, E0769
// ---------------------------------------------------------------------------

var ltBuiltinTypes = map[string]bool{
	"u8": true, "u16": true, "u32": true, "u64": true, "u128": true, "usize": true,
	"i8": true, "i16": true, "i32": true, "i64": true, "i128": true, "isize": true,
	"f32": true, "f64": true, "bool": true, "char": true, "str": true,
}

var ltPreludeTupleVariants = map[string]int{
	"Some": 1,
	"Ok":   1,
	"Err":  1,
}

var ltPreludeUnitVariants = map[string]bool{
	"None": true,
}

type ltModScope struct {
	parent    *ltModScope
	structs   map[string]*syntax.StructItem
	enums     map[string]*syntax.EnumItem
	traits    map[string]*syntax.TraitItem
	mods      map[string]*syntax.ModItem
	aliases   map[string]*syntax.TypeAliasItem
	consts    map[string]bool
	fns       map[string]bool
	uses      map[string]bool // explicitly imported value/type names (or "*" for glob)
	hasGlob   bool
	hasMacros bool
	// implMethods maps typeName -> methodName -> true (associated fns, not consts).
	implFns   map[string]map[string]bool
	implConst map[string]map[string]bool
	// traitFns maps traitName -> methodName -> true.
	traitFns   map[string]map[string]bool
	traitConst map[string]map[string]bool
	// importedVariants maps variantName -> true (from `use Enum::Var;` or `use Enum::*;`).
	importedVariants map[string]bool
	// localEnumVariants maps variantName -> *syntax.Variant when imported directly.
	resolvedVariants map[string]*ltVariantRef
}

type ltVariantRef struct {
	enumName string
	variant  *syntax.Variant
}

func newLtModScope(parent *ltModScope) *ltModScope {
	return &ltModScope{
		parent:           parent,
		structs:          map[string]*syntax.StructItem{},
		enums:            map[string]*syntax.EnumItem{},
		traits:           map[string]*syntax.TraitItem{},
		mods:             map[string]*syntax.ModItem{},
		aliases:          map[string]*syntax.TypeAliasItem{},
		consts:           map[string]bool{},
		fns:              map[string]bool{},
		uses:             map[string]bool{},
		implFns:          map[string]map[string]bool{},
		implConst:        map[string]map[string]bool{},
		traitFns:         map[string]map[string]bool{},
		traitConst:       map[string]map[string]bool{},
		importedVariants: map[string]bool{},
		resolvedVariants: map[string]*ltVariantRef{},
	}
}

func (ck *checker) ltPopulateScope(sc *ltModScope, items []syntax.Item) {
	for _, it := range items {
		if !ck.in.cfgAttrs(itemAttrs(it)) {
			continue
		}
		switch x := it.(type) {
		case *syntax.StructItem:
			sc.structs[x.Name] = x
		case *syntax.EnumItem:
			sc.enums[x.Name] = x
		case *syntax.TraitItem:
			sc.traits[x.Name] = x
			if sc.traitFns[x.Name] == nil {
				sc.traitFns[x.Name] = map[string]bool{}
			}
			if sc.traitConst[x.Name] == nil {
				sc.traitConst[x.Name] = map[string]bool{}
			}
			for _, sub := range x.Items {
				if !ck.in.cfgAttrs(itemAttrs(sub)) {
					continue
				}
				switch m := sub.(type) {
				case *syntax.FnItem:
					sc.traitFns[x.Name][m.Name] = true
				case *syntax.ConstItem:
					sc.traitConst[x.Name][m.Name] = true
				}
			}
		case *syntax.ModItem:
			sc.mods[x.Name] = x
		case *syntax.TypeAliasItem:
			sc.aliases[x.Name] = x
		case *syntax.ConstItem:
			if x.Name != "_" {
				sc.consts[x.Name] = true
			}
		case *syntax.FnItem:
			sc.fns[x.Name] = true
		case *syntax.UseItem:
			ltRecordUseTree(sc, nil, x.Tree)
		case *syntax.MacroItem:
			sc.hasMacros = true
		case *syntax.ImplItem:
			tyName := ltSimpleTypeName(x.SelfTy)
			if tyName != "" {
				if sc.implFns[tyName] == nil {
					sc.implFns[tyName] = map[string]bool{}
				}
				if sc.implConst[tyName] == nil {
					sc.implConst[tyName] = map[string]bool{}
				}
				for _, sub := range x.Items {
					if !ck.in.cfgAttrs(itemAttrs(sub)) {
						continue
					}
					switch m := sub.(type) {
					case *syntax.FnItem:
						sc.implFns[tyName][m.Name] = true
					case *syntax.ConstItem:
						sc.implConst[tyName][m.Name] = true
					}
				}
				if x.Trait != nil && len(x.Trait.Segments) > 0 {
					trName := x.Trait.Segments[len(x.Trait.Segments)-1].Name
					if fns := sc.lookupTraitFns(trName); fns != nil {
						for fnName := range fns {
							sc.implFns[tyName][fnName] = true
						}
					}
				}
			}
		}
	}
	// Resolve enum variant imports (`use Enum::Variant` / `use Enum::*`).
	for _, it := range items {
		if u, ok := it.(*syntax.UseItem); ok && ck.in.cfgAttrs(u.Attrs) {
			ltResolveUseEnumVariants(sc, nil, u.Tree)
		}
	}
	// Second pass for trait impls whose trait was defined after the impl.
	for _, it := range items {
		if x, ok := it.(*syntax.ImplItem); ok && ck.in.cfgAttrs(x.Attrs) && x.Trait != nil && len(x.Trait.Segments) > 0 {
			tyName := ltSimpleTypeName(x.SelfTy)
			trName := x.Trait.Segments[len(x.Trait.Segments)-1].Name
			if tyName != "" {
				if fns := sc.lookupTraitFns(trName); fns != nil {
					if sc.implFns[tyName] == nil {
						sc.implFns[tyName] = map[string]bool{}
					}
					for fnName := range fns {
						sc.implFns[tyName][fnName] = true
					}
				}
			}
		}
	}
}

func ltRecordUseTree(sc *ltModScope, prefix []string, t *syntax.UseTree) {
	if t == nil {
		return
	}
	cur := append(append([]string(nil), prefix...), t.Path...)
	if t.Glob {
		sc.hasGlob = true
		return
	}
	if len(t.Children) > 0 {
		for _, ch := range t.Children {
			ltRecordUseTree(sc, cur, ch)
		}
		return
	}
	if t.Rename != "" {
		if t.Rename != "_" {
			sc.uses[t.Rename] = true
		}
	} else if len(cur) > 0 {
		last := cur[len(cur)-1]
		if last == "self" && len(cur) >= 2 {
			last = cur[len(cur)-2]
		}
		sc.uses[last] = true
	}
}

func ltResolveUseEnumVariants(sc *ltModScope, prefix []string, t *syntax.UseTree) {
	if t == nil {
		return
	}
	cur := append(append([]string(nil), prefix...), t.Path...)
	if t.Glob {
		if len(cur) > 0 {
			enName := cur[len(cur)-1]
			if en := sc.lookupEnum(enName); en != nil {
				for i := range en.Variants {
					v := &en.Variants[i]
					sc.importedVariants[v.Name] = true
					sc.resolvedVariants[v.Name] = &ltVariantRef{enumName: en.Name, variant: v}
				}
			}
		}
		return
	}
	if len(t.Children) > 0 {
		for _, ch := range t.Children {
			ltResolveUseEnumVariants(sc, cur, ch)
		}
		return
	}
	if len(cur) >= 2 {
		enName := cur[len(cur)-2]
		vName := cur[len(cur)-1]
		if en := sc.lookupEnum(enName); en != nil {
			for i := range en.Variants {
				if en.Variants[i].Name == vName {
					bindName := vName
					if t.Rename != "" {
						bindName = t.Rename
					}
					sc.importedVariants[bindName] = true
					sc.resolvedVariants[bindName] = &ltVariantRef{enumName: en.Name, variant: &en.Variants[i]}
					break
				}
			}
		}
	}
}

func (sc *ltModScope) lookupStruct(name string) *syntax.StructItem {
	for cur := sc; cur != nil; cur = cur.parent {
		if s, ok := cur.structs[name]; ok {
			return s
		}
	}
	return nil
}

func (sc *ltModScope) lookupEnum(name string) *syntax.EnumItem {
	for cur := sc; cur != nil; cur = cur.parent {
		if e, ok := cur.enums[name]; ok {
			return e
		}
	}
	return nil
}

func (sc *ltModScope) lookupTraitFns(name string) map[string]bool {
	for cur := sc; cur != nil; cur = cur.parent {
		if m, ok := cur.traitFns[name]; ok {
			return m
		}
	}
	return nil
}

func (sc *ltModScope) lookupImplFn(tyName, fnName string) bool {
	for cur := sc; cur != nil; cur = cur.parent {
		if m, ok := cur.implFns[tyName]; ok && m[fnName] {
			if cm := cur.implConst[tyName]; cm != nil && cm[fnName] {
				return false
			}
			return true
		}
	}
	return false
}

func (sc *ltModScope) hasConst(name string) bool {
	for cur := sc; cur != nil; cur = cur.parent {
		if cur.consts[name] {
			return true
		}
	}
	return false
}

func (sc *ltModScope) hasImportedVariant(name string) bool {
	for cur := sc; cur != nil; cur = cur.parent {
		if cur.importedVariants[name] {
			return true
		}
	}
	return false
}

func ltSimpleTypeName(t syntax.Type) string {
	t = unparenType(t)
	if pt, ok := t.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) > 0 {
		return pt.Path.Segments[len(pt.Path.Segments)-1].Name
	}
	return ""
}

type ltFnCtx struct {
	scope          *ltModScope
	inImpl         bool
	inTrait        bool
	selfTypeName   string // struct/enum name if inside `impl Foo`
	typeParams     map[string]bool
	constParams    map[string]bool
	localConsts    map[string]bool
	localVars      map[string]bool
	varEnumTypes   map[string]string // local/param name -> local enum name (even behind &)
	varArrLens     map[string]int    // local/param name -> fixed array length (for [T; N] or &[T; N])
	varConstArrLen map[string]bool   // local/param name -> true if direct [T; N] where N is const param
	e0170Allowed   bool              // true if #[allow(bindings_with_variant_name)] is active
}

func (c *ltFnCtx) clone() *ltFnCtx {
	cp := *c
	cp.typeParams = copyStrBoolMap(c.typeParams)
	cp.constParams = copyStrBoolMap(c.constParams)
	cp.localConsts = copyStrBoolMap(c.localConsts)
	cp.localVars = copyStrBoolMap(c.localVars)
	cp.varEnumTypes = make(map[string]string, len(c.varEnumTypes))
	for k, v := range c.varEnumTypes {
		cp.varEnumTypes[k] = v
	}
	cp.varArrLens = make(map[string]int, len(c.varArrLens))
	for k, v := range c.varArrLens {
		cp.varArrLens[k] = v
	}
	cp.varConstArrLen = copyStrBoolMap(c.varConstArrLen)
	return &cp
}

func ltUpdateE0170Allowed(cur bool, attrs []syntax.Attr) bool {
	for _, a := range attrs {
		switch a.Path {
		case "allow":
			_, list, isList, _, _ := attrForm(a.Tokens)
			if isList {
				for _, it := range list {
					if len(it) == 1 && (it[0].Text == "bindings_with_variant_name" || it[0].Text == "warnings") {
						cur = true
					}
				}
			}
		case "deny", "forbid":
			_, list, isList, _, _ := attrForm(a.Tokens)
			if isList {
				for _, it := range list {
					if len(it) == 1 && it[0].Text == "bindings_with_variant_name" {
						cur = false
					}
				}
			}
		}
	}
	return cur
}

func (ck *checker) ltCheckStructsAndPatterns(f *syntax.File) {
	rootScope := newLtModScope(nil)
	ck.ltPopulateScope(rootScope, f.Items)
	rootAllowed := ltUpdateE0170Allowed(false, f.Attrs)

	var walkItems func(items []syntax.Item, sc *ltModScope, inImpl, inTrait bool, selfName string, tp, cp map[string]bool, e0170Allowed bool)
	walkItems = func(items []syntax.Item, sc *ltModScope, inImpl, inTrait bool, selfName string, tp, cp map[string]bool, e0170Allowed bool) {
		for _, it := range items {
			attrs := itemAttrs(it)
			if !ck.in.cfgAttrs(attrs) {
				continue
			}
			itemAllowed := ltUpdateE0170Allowed(e0170Allowed, attrs)
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					modAllowed := ltUpdateE0170Allowed(itemAllowed, x.InnerAttrs)
					sub := newLtModScope(nil) // Rust inline mod has its own namespace!
					ck.ltPopulateScope(sub, x.Items)
					walkItems(x.Items, sub, false, false, "", nil, nil, modAllowed)
				}
			case *syntax.ImplItem:
				ntp := copyStrBoolMap(tp)
				ncp := copyStrBoolMap(cp)
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						ntp[gp.Name] = true
					} else if gp.Kind == syntax.ConstParam {
						ncp[gp.Name] = true
					}
				}
				sn := ltSimpleTypeName(x.SelfTy)
				walkItems(x.Items, sc, true, false, sn, ntp, ncp, itemAllowed)
			case *syntax.TraitItem:
				ntp := copyStrBoolMap(tp)
				ncp := copyStrBoolMap(cp)
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						ntp[gp.Name] = true
					} else if gp.Kind == syntax.ConstParam {
						ncp[gp.Name] = true
					}
				}
				walkItems(x.Items, sc, false, true, "", ntp, ncp, itemAllowed)
			case *syntax.FnItem:
				ctx := &ltFnCtx{
					scope:          sc,
					inImpl:         inImpl,
					inTrait:        inTrait,
					selfTypeName:   selfName,
					typeParams:     copyStrBoolMap(tp),
					constParams:    copyStrBoolMap(cp),
					localConsts:    map[string]bool{},
					localVars:      map[string]bool{},
					varEnumTypes:   map[string]string{},
					varArrLens:     map[string]int{},
					varConstArrLen: map[string]bool{},
					e0170Allowed:   itemAllowed,
				}
				for _, gp := range x.Sig.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						ctx.typeParams[gp.Name] = true
					} else if gp.Kind == syntax.ConstParam {
						ctx.constParams[gp.Name] = true
					}
				}
				// Check parameter patterns & record param types.
				if x.Sig.SelfParam != nil && selfName != "" {
					if sc.lookupEnum(selfName) != nil {
						ctx.varEnumTypes["self"] = selfName
					}
				}
				for _, p := range x.Sig.Params {
					if !ck.in.cfgAttrs(p.Attrs) {
						continue
					}
					enName := ltTypeEnumName(p.Type, sc, selfName)
					arrLen, isConstArr := ltTypeArrayInfo(p.Type, ctx.constParams)
					ck.ltCheckPat(p.Pat, ctx, enName, arrLen, isConstArr, false)
					if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
						ctx.localVars[ip.Name] = true
						if enName != "" {
							ctx.varEnumTypes[ip.Name] = enName
						}
						if arrLen >= 0 {
							ctx.varArrLens[ip.Name] = arrLen
						}
						if isConstArr {
							ctx.varConstArrLen[ip.Name] = true
						}
					}
				}
				if x.Body != nil {
					ck.ltWalkBlock(x.Body, ctx)
				}
			case *syntax.ConstItem:
				if x.Value != nil {
					ctx := &ltFnCtx{
						scope: sc, inImpl: inImpl, inTrait: inTrait, selfTypeName: selfName,
						typeParams: copyStrBoolMap(tp), constParams: copyStrBoolMap(cp),
						localConsts: map[string]bool{}, localVars: map[string]bool{},
						varEnumTypes: map[string]string{}, varArrLens: map[string]int{},
						varConstArrLen: map[string]bool{}, e0170Allowed: itemAllowed,
					}
					ck.ltWalkExpr(x.Value, ctx)
				}
			case *syntax.StaticItem:
				if x.Value != nil {
					ctx := &ltFnCtx{
						scope: sc, inImpl: inImpl, inTrait: inTrait, selfTypeName: selfName,
						typeParams: copyStrBoolMap(tp), constParams: copyStrBoolMap(cp),
						localConsts: map[string]bool{}, localVars: map[string]bool{},
						varEnumTypes: map[string]string{}, varArrLens: map[string]int{},
						varConstArrLen: map[string]bool{}, e0170Allowed: itemAllowed,
					}
					ck.ltWalkExpr(x.Value, ctx)
				}
			}
		}
	}
	walkItems(f.Items, rootScope, false, false, "", nil, nil, rootAllowed)
}

func ltTypeEnumName(t syntax.Type, sc *ltModScope, selfName string) string {
	for {
		t = unparenType(t)
		if rt, ok := t.(*syntax.RefType); ok {
			t = rt.Elem
			continue
		}
		break
	}
	name := ltSimpleTypeName(t)
	if name == "Self" && selfName != "" {
		name = selfName
	}
	if name != "" && sc.lookupEnum(name) != nil {
		return name
	}
	return ""
}

func ltTypeArrayInfo(t syntax.Type, constParams map[string]bool) (arrLen int, isConstArr bool) {
	t = unparenType(t)
	isRef := false
	if rt, ok := t.(*syntax.RefType); ok {
		isRef = true
		t = unparenType(rt.Elem)
	}
	at, ok := t.(*syntax.ArrayType)
	if !ok {
		return -1, false
	}
	if n, ok := ltEvalSimpleUint(at.Len); ok && n <= 1_000_000 {
		return int(n), false
	}
	if !isRef {
		if pe, ok := at.Len.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && constParams[pe.Path.Segments[0].Name] {
			return -1, true
		}
	}
	return -1, false
}

func ltExprArrayLen(e syntax.Expr, ctx *ltFnCtx) (int, bool) {
	if e == nil {
		return -1, false
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ltExprArrayLen(x.X, ctx)
	case *syntax.RefExpr:
		// &[a, b, c] has known array length, NOT slice.
		n, _ := ltExprArrayLen(x.X, ctx)
		return n, false
	case *syntax.ArrayExpr:
		return len(x.Elems), false
	case *syntax.ArrayRepeatExpr:
		if n, ok := ltEvalSimpleUint(x.Len); ok && n <= 1_000_000 {
			return int(n), false
		}
	case *syntax.PathExpr:
		if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 1 {
			name := x.Path.Segments[0].Name
			if n, ok := ctx.varArrLens[name]; ok {
				return n, false
			}
			if ctx.varConstArrLen[name] {
				return -1, true
			}
		}
	}
	return -1, false
}

func ltExprEnumName(e syntax.Expr, ctx *ltFnCtx) string {
	if e == nil {
		return ""
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ltExprEnumName(x.X, ctx)
	case *syntax.RefExpr:
		return ltExprEnumName(x.X, ctx)
	case *syntax.PathExpr:
		if x.Path != nil && x.Path.QSelf == nil {
			if len(x.Path.Segments) == 1 {
				name := x.Path.Segments[0].Name
				if en, ok := ctx.varEnumTypes[name]; ok {
					return en
				}
			} else if len(x.Path.Segments) == 2 {
				enName := x.Path.Segments[0].Name
				if enName == "Self" && ctx.selfTypeName != "" {
					enName = ctx.selfTypeName
				}
				if ctx.scope.lookupEnum(enName) != nil {
					return enName
				}
			}
		}
	case *syntax.CallExpr:
		if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && pe.Path.QSelf == nil && len(pe.Path.Segments) == 2 {
			enName := pe.Path.Segments[0].Name
			if enName == "Self" && ctx.selfTypeName != "" {
				enName = ctx.selfTypeName
			}
			if ctx.scope.lookupEnum(enName) != nil {
				return enName
			}
		}
	case *syntax.StructExpr:
		if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 2 {
			enName := x.Path.Segments[0].Name
			if enName == "Self" && ctx.selfTypeName != "" {
				enName = ctx.selfTypeName
			}
			if ctx.scope.lookupEnum(enName) != nil {
				return enName
			}
		}
	}
	return ""
}

func (ck *checker) ltWalkBlock(blk *syntax.BlockExpr, parentCtx *ltFnCtx) {
	if blk == nil {
		return
	}
	ctx := parentCtx.clone()
	ctx.e0170Allowed = ltUpdateE0170Allowed(ctx.e0170Allowed, blk.Attrs)
	// First collect any local items (structs, enums, consts, uses) in this block into a child scope.
	hasLocalItem := false
	for _, st := range blk.Stmts {
		if is, ok := st.(*syntax.ItemStmt); ok && is.Item != nil && ck.in.cfgAttrs(itemAttrs(is.Item)) {
			hasLocalItem = true
			break
		}
	}
	if hasLocalItem {
		subScope := newLtModScope(ctx.scope)
		var localItems []syntax.Item
		for _, st := range blk.Stmts {
			if is, ok := st.(*syntax.ItemStmt); ok && is.Item != nil && ck.in.cfgAttrs(itemAttrs(is.Item)) {
				localItems = append(localItems, is.Item)
			}
		}
		ck.ltPopulateScope(subScope, localItems)
		ctx.scope = subScope
	}
	for _, st := range blk.Stmts {
		switch s := st.(type) {
		case *syntax.LetStmt:
			if !ck.in.cfgAttrs(s.Attrs) {
				continue
			}
			ck.ltWalkExpr(s.Init, ctx)
			if s.Else != nil {
				ck.ltWalkBlock(s.Else, ctx)
			}
			enName := ltTypeEnumName(s.Type, ctx.scope, ctx.selfTypeName)
			if enName == "" {
				enName = ltExprEnumName(s.Init, ctx)
			}
			arrLen, isConstArr := -1, false
			if s.Type != nil {
				arrLen, isConstArr = ltTypeArrayInfo(s.Type, ctx.constParams)
			} else {
				arrLen, isConstArr = ltExprArrayLen(s.Init, ctx)
			}
			savedAllow := ctx.e0170Allowed
			ctx.e0170Allowed = ltUpdateE0170Allowed(ctx.e0170Allowed, s.Attrs)
			ck.ltCheckPat(s.Pat, ctx, enName, arrLen, isConstArr, false)
			ctx.e0170Allowed = savedAllow
			if ip, ok := s.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
				ctx.localVars[ip.Name] = true
				delete(ctx.varEnumTypes, ip.Name)
				delete(ctx.varArrLens, ip.Name)
				delete(ctx.varConstArrLen, ip.Name)
				if enName != "" {
					ctx.varEnumTypes[ip.Name] = enName
				}
				if arrLen >= 0 {
					ctx.varArrLens[ip.Name] = arrLen
				}
				if isConstArr {
					ctx.varConstArrLen[ip.Name] = true
				}
			}
		case *syntax.ExprStmt:
			if !ck.in.cfgAttrs(s.Attrs) {
				continue
			}
			ck.ltWalkExpr(s.Expr, ctx)
		case *syntax.ItemStmt:
			if s.Item == nil || !ck.in.cfgAttrs(itemAttrs(s.Item)) {
				continue
			}
			switch it := s.Item.(type) {
			case *syntax.ConstItem:
				if it.Name != "_" {
					ctx.localConsts[it.Name] = true
				}
				ck.ltWalkExpr(it.Value, ctx)
			case *syntax.FnItem:
				// Nested fn does NOT inherit outer generics or local vars.
				fnCtx := &ltFnCtx{
					scope:          ctx.scope,
					typeParams:     map[string]bool{},
					constParams:    map[string]bool{},
					localConsts:    map[string]bool{},
					localVars:      map[string]bool{},
					varEnumTypes:   map[string]string{},
					varArrLens:     map[string]int{},
					varConstArrLen: map[string]bool{},
					e0170Allowed:   ltUpdateE0170Allowed(ctx.e0170Allowed, it.Attrs),
				}
				for _, gp := range it.Sig.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						fnCtx.typeParams[gp.Name] = true
					} else if gp.Kind == syntax.ConstParam {
						fnCtx.constParams[gp.Name] = true
					}
				}
				for _, p := range it.Sig.Params {
					if !ck.in.cfgAttrs(p.Attrs) {
						continue
					}
					enName := ltTypeEnumName(p.Type, fnCtx.scope, "")
					arrLen, isConstArr := ltTypeArrayInfo(p.Type, fnCtx.constParams)
					ck.ltCheckPat(p.Pat, fnCtx, enName, arrLen, isConstArr, false)
					if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
						fnCtx.localVars[ip.Name] = true
						if enName != "" {
							fnCtx.varEnumTypes[ip.Name] = enName
						}
						if arrLen >= 0 {
							fnCtx.varArrLens[ip.Name] = arrLen
						}
						if isConstArr {
							fnCtx.varConstArrLen[ip.Name] = true
						}
					}
				}
				if it.Body != nil {
					ck.ltWalkBlock(it.Body, fnCtx)
				}
			}
		}
	}
}

func (ck *checker) ltWalkExpr(e syntax.Expr, ctx *ltFnCtx) {
	if e == nil {
		return
	}
	switch x := e.(type) {
	case *syntax.BlockExpr:
		ck.ltWalkBlock(x, ctx)
	case *syntax.StructExpr:
		ck.ltCheckStructExpr(x, ctx)
		for _, f := range x.Fields {
			ck.ltWalkExpr(f.Value, ctx)
		}
		ck.ltWalkExpr(x.Base, ctx)
	case *syntax.PathExpr:
		ck.ltCheckPathExprValue(x.Path, ctx)
	case *syntax.CallExpr:
		if pe, ok := x.Fn.(*syntax.PathExpr); ok {
			ck.ltCheckPathExprValue(pe.Path, ctx)
		} else {
			ck.ltWalkExpr(x.Fn, ctx)
		}
		for _, a := range x.Args {
			ck.ltWalkExpr(a, ctx)
		}
	case *syntax.MatchExpr:
		ck.ltWalkExpr(x.X, ctx)
		enName := ltExprEnumName(x.X, ctx)
		arrLen, isConstArr := ltExprArrayLen(x.X, ctx)
		for _, arm := range x.Arms {
			if !ck.in.cfgAttrs(arm.Attrs) {
				continue
			}
			armCtx := ctx.clone()
			armCtx.e0170Allowed = ltUpdateE0170Allowed(armCtx.e0170Allowed, arm.Attrs)
			ck.ltCheckPat(arm.Pat, armCtx, enName, arrLen, isConstArr, true)
			ck.ltWalkExpr(arm.Guard, armCtx)
			ck.ltWalkExpr(arm.Body, armCtx)
		}
	case *syntax.IfExpr:
		ck.ltWalkExpr(x.Cond, ctx)
		ck.ltWalkBlock(x.Then, ctx)
		ck.ltWalkExpr(x.Else, ctx)
	case *syntax.LetExpr:
		ck.ltWalkExpr(x.X, ctx)
		enName := ltExprEnumName(x.X, ctx)
		arrLen, isConstArr := ltExprArrayLen(x.X, ctx)
		ck.ltCheckPat(x.Pat, ctx, enName, arrLen, isConstArr, true)
	case *syntax.WhileExpr:
		ck.ltWalkExpr(x.Cond, ctx)
		ck.ltWalkBlock(x.Body, ctx)
	case *syntax.LoopExpr:
		ck.ltWalkBlock(x.Body, ctx)
	case *syntax.ForExpr:
		ck.ltWalkExpr(x.Iter, ctx)
		bodyCtx := ctx.clone()
		ck.ltCheckPat(x.Pat, bodyCtx, "", -1, false, false)
		ck.ltWalkBlock(x.Body, bodyCtx)
	case *syntax.ClosureExpr:
		clCtx := ctx.clone()
		for _, p := range x.Params {
			enName := ltTypeEnumName(p.Type, clCtx.scope, clCtx.selfTypeName)
			arrLen, isConstArr := ltTypeArrayInfo(p.Type, clCtx.constParams)
			ck.ltCheckPat(p.Pat, clCtx, enName, arrLen, isConstArr, false)
		}
		ck.ltWalkExpr(x.Body, clCtx)
	case *syntax.AssignExpr:
		// Check destructuring slice assignment `[a, a, b] = [1, 2]` (E0527/E0528).
		if x.Op == "=" {
			if lhsArr, ok := x.L.(*syntax.ArrayExpr); ok {
				if rLen, _ := ltExprArrayLen(x.R, ctx); rLen >= 0 {
					hasRest := false
					nonRest := 0
					for _, el := range lhsArr.Elems {
						if re, ok := el.(*syntax.RangeExpr); ok && re.Lo == nil && re.Hi == nil {
							hasRest = true
						} else {
							nonRest++
						}
					}
					if !hasRest && nonRest != rLen {
						ck.errorf(lhsArr.Pos, "E0527", "pattern requires %d elements but array has %d", nonRest, rLen)
					} else if hasRest && nonRest > rLen {
						ck.errorf(lhsArr.Pos, "E0528", "pattern requires at least %d elements but array has %d", nonRest, rLen)
					}
				}
			}
		}
		ck.ltWalkExpr(x.L, ctx)
		ck.ltWalkExpr(x.R, ctx)
	case *syntax.BinaryExpr:
		ck.ltWalkExpr(x.L, ctx)
		ck.ltWalkExpr(x.R, ctx)
	case *syntax.UnaryExpr:
		ck.ltWalkExpr(x.X, ctx)
	case *syntax.RefExpr:
		ck.ltWalkExpr(x.X, ctx)
	case *syntax.ParenExpr:
		ck.ltWalkExpr(x.X, ctx)
	case *syntax.TupleExpr:
		for _, el := range x.Elems {
			ck.ltWalkExpr(el, ctx)
		}
	case *syntax.ArrayExpr:
		for _, el := range x.Elems {
			ck.ltWalkExpr(el, ctx)
		}
	case *syntax.ArrayRepeatExpr:
		ck.ltWalkExpr(x.Elem, ctx)
		ck.ltWalkExpr(x.Len, ctx)
	case *syntax.MethodCallExpr:
		ck.ltWalkExpr(x.Recv, ctx)
		for _, a := range x.Args {
			ck.ltWalkExpr(a, ctx)
		}
	case *syntax.FieldExpr:
		ck.ltWalkExpr(x.X, ctx)
	case *syntax.IndexExpr:
		ck.ltWalkExpr(x.X, ctx)
		ck.ltWalkExpr(x.Index, ctx)
	case *syntax.CastExpr:
		ck.ltWalkExpr(x.X, ctx)
	case *syntax.TryExpr:
		ck.ltWalkExpr(x.X, ctx)
	case *syntax.AwaitExpr:
		ck.ltWalkExpr(x.X, ctx)
	case *syntax.RangeExpr:
		ck.ltWalkExpr(x.Lo, ctx)
		ck.ltWalkExpr(x.Hi, ctx)
	case *syntax.ReturnExpr:
		ck.ltWalkExpr(x.X, ctx)
	case *syntax.BreakExpr:
		ck.ltWalkExpr(x.X, ctx)
	}
}

func (ck *checker) ltCheckStructExpr(se *syntax.StructExpr, ctx *ltFnCtx) {
	// E0062: duplicate field in struct literal.
	seen := map[string]bool{}
	for _, f := range se.Fields {
		if seen[f.Name] {
			ck.errorf(f.Pos, "E0062", "field `%s` specified more than once", f.Name)
		}
		seen[f.Name] = true
	}

	if se.Path == nil || se.Path.QSelf != nil || len(se.Path.Segments) == 0 {
		return
	}
	// Check non-struct targets (E0071, E0574) and FRU on enum variant (E0436).
	if len(se.Path.Segments) == 1 && !se.Path.Global {
		name := se.Path.Segments[0].Name
		if name == "Self" {
			if ctx.inTrait {
				ck.errorf(se.Path.Pos, "E0071", "expected struct, variant or union type, found type parameter `Self`")
			}
			return
		}
		if ctx.typeParams[name] {
			ck.errorf(se.Path.Pos, "E0574", "expected struct, variant or union type, found type parameter `%s`", name)
			return
		}
		if ltBuiltinTypes[name] {
			ck.errorf(se.Path.Pos, "E0574", "expected struct, variant or union type, found builtin type `%s`", name)
			return
		}
		// Check current scope (non-struct types):
		if ctx.scope.structs[name] == nil && !ctx.scope.uses[name] {
			if _, ok := ctx.scope.traits[name]; ok {
				ck.errorf(se.Path.Pos, "E0574", "expected struct, variant or union type, found trait `%s`", name)
				return
			}
			if _, ok := ctx.scope.mods[name]; ok {
				ck.errorf(se.Path.Pos, "E0574", "expected struct, variant or union type, found module `%s`", name)
				return
			}
			if _, ok := ctx.scope.enums[name]; ok {
				ck.errorf(se.Path.Pos, "E0574", "expected struct, variant or union type, found enum `%s`", name)
				return
			}
			if al, ok := ctx.scope.aliases[name]; ok && al.Type != nil {
				targetName := ltSimpleTypeName(al.Type)
				if targetName != "" && ctx.scope.lookupEnum(targetName) != nil {
					ck.errorf(se.Path.Pos, "E0071", "expected struct, variant or union type, found `%s`", targetName)
					return
				}
			}
		}
		// E0436: FRU on imported enum variant.
		if se.Base != nil {
			if vr, ok := ctx.scope.resolvedVariants[name]; ok && vr != nil {
				ck.errorf(se.Base.ExprPos(), "E0436", "functional record update syntax requires a struct")
			}
		}
	} else if len(se.Path.Segments) == 2 && !se.Path.Global {
		enName := se.Path.Segments[0].Name
		if enName == "Self" && ctx.selfTypeName != "" {
			enName = ctx.selfTypeName
		}
		vName := se.Path.Segments[1].Name
		if en := ctx.scope.lookupEnum(enName); en != nil {
			for i := range en.Variants {
				if en.Variants[i].Name == vName {
					if se.Base != nil {
						ck.errorf(se.Base.ExprPos(), "E0436", "functional record update syntax requires a struct")
					}
					break
				}
			}
		}
	}
}

func (ck *checker) ltCheckPathExprValue(p *syntax.Path, ctx *ltFnCtx) {
	if p == nil || p.QSelf != nil || p.Global || len(p.Segments) != 2 {
		return
	}
	enName := p.Segments[0].Name
	if enName == "Self" && ctx.selfTypeName != "" {
		enName = ctx.selfTypeName
	}
	vName := p.Segments[1].Name
	if en := ctx.scope.lookupEnum(enName); en != nil {
		for i := range en.Variants {
			if en.Variants[i].Name == vName && en.Variants[i].Kind == syntax.NamedFields {
				ck.errorf(p.Pos, "E0533", "expected value, found struct variant `%s::%s`", enName, vName)
				return
			}
		}
	}
}

func (ck *checker) ltResolveStructOrVariant(p *syntax.Path, ctx *ltFnCtx) (name string, kind syntax.StructKind, fields []syntax.Field, isUnion, isNonExhaustive, found bool) {
	if p == nil || p.QSelf != nil || p.Global || len(p.Segments) == 0 {
		return "", 0, nil, false, false, false
	}
	if len(p.Segments) == 1 {
		seg := p.Segments[0].Name
		if seg == "Self" && ctx.selfTypeName != "" {
			seg = ctx.selfTypeName
		}
		// Innermost scope first: a fn-body `use St::*` variant `Group` shadows
		// a module-level `struct Group` (regex-syntax pop_group).
		for sc := ctx.scope; sc != nil; sc = sc.parent {
			if st, ok := sc.structs[seg]; ok && st != nil {
				if attrMacroOn(st.Attrs) {
					break
				}
				return st.Name, st.Kind, st.Fields, st.Union, hasAttr(st.Attrs, "non_exhaustive"), true
			}
			if vr, ok := sc.resolvedVariants[seg]; ok && vr != nil {
				en := sc.lookupEnum(vr.enumName)
				nonEx := hasAttr(vr.variant.Attrs, "non_exhaustive") || (en != nil && hasAttr(en.Attrs, "non_exhaustive"))
				return vr.enumName + "::" + vr.variant.Name, vr.variant.Kind, vr.variant.Fields, false, nonEx, true
			}
		}
		return "", 0, nil, false, false, false
	}
	if len(p.Segments) == 2 {
		enName := p.Segments[0].Name
		if enName == "Self" && ctx.selfTypeName != "" {
			enName = ctx.selfTypeName
		}
		vName := p.Segments[1].Name
		if en := ctx.scope.lookupEnum(enName); en != nil && !attrMacroOn(en.Attrs) {
			for i := range en.Variants {
				v := &en.Variants[i]
				if v.Name == vName && ck.in.cfgAttrs(v.Attrs) {
					nonEx := hasAttr(v.Attrs, "non_exhaustive") || hasAttr(en.Attrs, "non_exhaustive")
					return en.Name + "::" + v.Name, v.Kind, v.Fields, false, nonEx, true
				}
			}
		}
	}
	return "", 0, nil, false, false, false
}

func (ck *checker) ltCheckPat(p syntax.Pat, ctx *ltFnCtx, enumHint string, arrLen int, isConstArr bool, inRefutable bool) {
	if p == nil {
		return
	}
	switch x := p.(type) {
	case *syntax.ParenPat:
		ck.ltCheckPat(x.Elem, ctx, enumHint, arrLen, isConstArr, inRefutable)
	case *syntax.RefPat:
		ck.ltCheckPat(x.Elem, ctx, enumHint, arrLen, isConstArr, inRefutable)
	case *syntax.BoxPat:
		ck.ltCheckPat(x.Elem, ctx, "", -1, false, inRefutable)
	case *syntax.OrPat:
		for _, alt := range x.Alts {
			ck.ltCheckPat(alt, ctx, enumHint, arrLen, isConstArr, inRefutable)
		}
	case *syntax.TuplePat:
		for _, el := range x.Elems {
			ck.ltCheckPat(el, ctx, "", -1, false, inRefutable)
		}
	case *syntax.SlicePat:
		hasRest := false
		nonRest := 0
		for _, el := range x.Elems {
			if ltIsRestPat(el) {
				hasRest = true
			} else {
				nonRest++
			}
		}
		if isConstArr && hasRest {
			ck.errorf(x.Pos, "E0730", "cannot pattern-match on an array without a fixed length")
		} else if arrLen >= 0 {
			if !hasRest && nonRest != arrLen {
				ck.errorf(x.Pos, "E0527", "pattern requires %d elements but array has %d", nonRest, arrLen)
			} else if hasRest && nonRest > arrLen {
				ck.errorf(x.Pos, "E0528", "pattern requires at least %d elements but array has %d", nonRest, arrLen)
			}
		}
		for _, el := range x.Elems {
			ck.ltCheckPat(el, ctx, "", -1, false, inRefutable)
		}
	case *syntax.IdentPat:
		// E0531 / E0532: keyword `Self` / `crate` as pattern identifier.
		if x.Name == "Self" && !ctx.inImpl && !ctx.inTrait {
			ck.errorf(x.Pos, "E0531", "cannot find unit struct, unit variant or constant `Self` in this scope")
			return
		}
		if x.Name == "crate" {
			ck.errorf(x.Pos, "E0532", "cannot find unit struct, unit variant or constant `crate` in this scope")
			return
		}
		// E0530 / E0158: const parameter or constant or unit variant in pattern.
		if x.Sub != nil || x.Mut || x.ByRef {
			// Forced binding: cannot shadow const param, const, or unit variant (E0530).
			if ctx.constParams[x.Name] {
				ck.errorf(x.Pos, "E0530", "bindings cannot shadow const parameters")
			} else if ctx.localConsts[x.Name] || ctx.scope.hasConst(x.Name) {
				ck.errorf(x.Pos, "E0530", "bindings cannot shadow constants")
			} else if ltPreludeUnitVariants[x.Name] || ctx.scope.hasImportedVariant(x.Name) {
				ck.errorf(x.Pos, "E0530", "bindings cannot shadow unit variants")
			}
		} else {
			// Bare ident: if it names a const parameter -> E0158!
			if ctx.constParams[x.Name] {
				ck.errorf(x.Pos, "E0158", "constant parameters cannot be referenced in patterns")
				return
			}
			// E0170: binding named the same as a unit variant of the matched enum.
			if enumHint != "" && !ctx.e0170Allowed &&
				!ctx.scope.hasConst(x.Name) && !ctx.localConsts[x.Name] &&
				!ctx.scope.hasImportedVariant(x.Name) && !ctx.scope.hasGlob &&
				!ltPreludeUnitVariants[x.Name] {
				if en := ctx.scope.lookupEnum(enumHint); en != nil {
					for i := range en.Variants {
						v := &en.Variants[i]
						if v.Name == x.Name && v.Kind == syntax.UnitStruct && ck.in.cfgAttrs(v.Attrs) {
							ck.errorf(x.Pos, "E0170", "pattern binding `%s` is named the same as one of the variants of the type `%s`", x.Name, en.Name)
							break
						}
					}
				}
			}
		}
		ck.ltCheckPat(x.Sub, ctx, enumHint, arrLen, isConstArr, inRefutable)
	case *syntax.PathPat:
		ck.ltCheckPathPat(x.Path, ctx)
	case *syntax.RangePat:
		if pe, ok := x.Lo.(*syntax.PathExpr); ok {
			ck.ltCheckPathPat(pe.Path, ctx)
		}
		if pe, ok := x.Hi.(*syntax.PathExpr); ok {
			ck.ltCheckPathPat(pe.Path, ctx)
		}
	case *syntax.StructPat:
		ck.ltCheckStructPat(x, ctx)
	case *syntax.TupleStructPat:
		ck.ltCheckTupleStructPat(x, ctx)
	}
}

func ltIsRestPat(p syntax.Pat) bool {
	if _, ok := p.(*syntax.RestPat); ok {
		return true
	}
	if ip, ok := p.(*syntax.IdentPat); ok && ip.Sub != nil {
		if _, ok := ip.Sub.(*syntax.RestPat); ok {
			return true
		}
	}
	return false
}

func (ck *checker) ltCheckPathPat(p *syntax.Path, ctx *ltFnCtx) {
	if p == nil || len(p.Segments) == 0 {
		return
	}
	// Single-segment keyword checks.
	if p.QSelf == nil && !p.Global && len(p.Segments) == 1 {
		name := p.Segments[0].Name
		if name == "Self" && !ctx.inImpl && !ctx.inTrait {
			ck.errorf(p.Pos, "E0531", "cannot find unit struct, unit variant or constant `Self` in this scope")
			return
		}
		if name == "crate" {
			ck.errorf(p.Pos, "E0532", "cannot find unit struct, unit variant or constant `crate` in this scope")
			return
		}
		if ctx.constParams[name] {
			ck.errorf(p.Pos, "E0158", "constant parameters cannot be referenced in patterns")
			return
		}
	}
	// E0158: associated constant on type parameter (`A::X`) or generic QSelf (`<Thing<N>>::A`).
	if p.QSelf == nil && !p.Global && len(p.Segments) >= 2 {
		if ctx.typeParams[p.Segments[0].Name] {
			ck.errorf(p.Pos, "E0158", "constant pattern cannot depend on generic parameters")
			return
		}
	}
	if p.QSelf != nil {
		if ltTypeMentionsGeneric(p.QSelf, ctx.typeParams, ctx.constParams) {
			// Skip `<T as Trait>::ASSOC` when Trait may have a blanket impl whose const doesn't use T.
			if p.QTrait == nil {
				ck.errorf(p.Pos, "E0158", "constant pattern cannot depend on generic parameters")
				return
			}
		}
		// E0532 / E0533: `<Foo>::bar` or `<Foo as MyTrait>::trait_bar` naming an associated function.
		last := p.Segments[len(p.Segments)-1].Name
		if p.QTrait != nil && len(p.QTrait.Segments) > 0 {
			trName := p.QTrait.Segments[len(p.QTrait.Segments)-1].Name
			if fns := ctx.scope.lookupTraitFns(trName); fns != nil && fns[last] {
				ck.errorf(p.Pos, "E0532", "expected unit struct, unit variant or constant, found associated function")
				return
			}
		} else {
			tyName := ltSimpleTypeName(p.QSelf)
			if tyName != "" && ctx.scope.lookupImplFn(tyName, last) {
				ck.errorf(p.Pos, "E0533", "expected unit struct, unit variant or constant, found associated function")
				return
			}
		}
		// `<S as Tr>::A::f` (multi-segment qualified path ending in known associated fn)
		if len(p.Segments) >= 2 && p.Segments[len(p.Segments)-1].Args != nil {
			// Check if last segment matches any impl fn in scope.
			for _, fns := range ctx.scope.implFns {
				if fns[last] {
					ck.errorf(p.Pos, "E0533", "expected unit struct, unit variant or constant, found associated function")
					return
				}
			}
		}
		return
	}
	// Two-segment path `Type::item` or `Self::Variant`.
	if !p.Global && len(p.Segments) == 2 {
		head := p.Segments[0].Name
		if head == "Self" && ctx.selfTypeName != "" {
			head = ctx.selfTypeName
		}
		tail := p.Segments[1].Name
		// E0533: tuple or struct variant used as unit pattern through `Self::A` (regular `Enum::Variant` is checked by patkinds.go).
		if p.Segments[0].Name == "Self" {
			if en := ctx.scope.lookupEnum(head); en != nil {
				for i := range en.Variants {
					v := &en.Variants[i]
					if v.Name == tail && ck.in.cfgAttrs(v.Attrs) && v.Kind != syntax.UnitStruct {
						ck.errorf(p.Pos, "E0533", "expected unit struct, unit variant or constant, found non-unit variant `%s::%s`", head, tail)
						return
					}
				}
			}
		}
		// E0533: associated function used in pattern (`Foo::bar`).
		if ctx.scope.lookupImplFn(head, tail) {
			ck.errorf(p.Pos, "E0533", "expected unit struct, unit variant or constant, found associated function `%s::%s`", head, tail)
			return
		}
	}
}

func ltTypeMentionsGeneric(t syntax.Type, tp, cp map[string]bool) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.PathType:
			if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 1 {
				if tp[x.Path.Segments[0].Name] || cp[x.Path.Segments[0].Name] {
					found = true
					return false
				}
			}
		case *syntax.PathExpr:
			if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 1 {
				if cp[x.Path.Segments[0].Name] {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func (ck *checker) ltCheckStructPat(sp *syntax.StructPat, ctx *ltFnCtx) {
	// E0025: duplicate field bound in struct pattern.
	seen := map[string]bool{}
	for _, f := range sp.Fields {
		if !ck.in.cfgAttrs(f.Attrs) {
			continue
		}
		if seen[f.Name] {
			ck.errorf(sp.Path.Pos, "E0025", "field `%s` bound multiple times in the pattern", f.Name)
		}
		seen[f.Name] = true
		ck.ltCheckPat(f.Pat, ctx, "", -1, false, true)
	}
	if sp.Path == nil || sp.Path.QSelf != nil || len(sp.Path.Segments) == 0 {
		return
	}
	// Non-struct targets (E0071, E0574):
	if len(sp.Path.Segments) == 1 && !sp.Path.Global {
		name := sp.Path.Segments[0].Name
		if name == "Self" {
			if ctx.inTrait {
				ck.errorf(sp.Path.Pos, "E0071", "expected struct, variant or union type, found type parameter `Self`")
			}
			return
		}
		if ctx.typeParams[name] {
			ck.errorf(sp.Path.Pos, "E0574", "expected struct, variant or union type, found type parameter `%s`", name)
			return
		}
		if ltBuiltinTypes[name] {
			ck.errorf(sp.Path.Pos, "E0574", "expected struct, variant or union type, found builtin type `%s`", name)
			return
		}
		if ctx.scope.structs[name] == nil && !ctx.scope.uses[name] {
			if _, ok := ctx.scope.traits[name]; ok {
				ck.errorf(sp.Path.Pos, "E0574", "expected struct, variant or union type, found trait `%s`", name)
				return
			}
			if _, ok := ctx.scope.mods[name]; ok {
				ck.errorf(sp.Path.Pos, "E0574", "expected struct, variant or union type, found module `%s`", name)
				return
			}
			if _, ok := ctx.scope.enums[name]; ok {
				ck.errorf(sp.Path.Pos, "E0574", "expected struct, variant or union type, found enum `%s`", name)
				return
			}
		}
	}

	// Resolve local struct or enum variant for E0769 / E0026 / E0027.
	fullName, kind, fields, isUnion, isNonEx, found := ck.ltResolveStructOrVariant(sp.Path, ctx)
	if !found || isUnion {
		return
	}
	var keptFields []syntax.Field
	for _, fld := range fields {
		if ck.in.cfgAttrs(fld.Attrs) {
			keptFields = append(keptFields, fld)
		}
	}

	switch kind {
	case syntax.TupleFields:
		// E0769: tuple struct/variant written as empty `{}` (when it has fields) or with non-numeric field names.
		if !sp.Rest && len(sp.Fields) == 0 && len(keptFields) > 0 {
			ck.errorf(sp.Path.Pos, "E0769", "tuple variant `%s` written as struct variant", fullName)
			return
		}
		hasNonIndex := false
		for _, f := range sp.Fields {
			if !ck.in.cfgAttrs(f.Attrs) {
				continue
			}
			if _, err := strconv.Atoi(f.Name); err != nil {
				hasNonIndex = true
				break
			}
		}
		if hasNonIndex {
			ck.errorf(sp.Path.Pos, "E0769", "tuple variant `%s` written as struct variant", fullName)
			return
		}
		// Numeric indices on tuple struct/variant: check E0026 (out of bounds) and E0027 (missing index).
		mentionedIdx := map[int]bool{}
		for _, f := range sp.Fields {
			if !ck.in.cfgAttrs(f.Attrs) {
				continue
			}
			idx, err := strconv.Atoi(f.Name)
			if err != nil || idx < 0 || idx >= len(keptFields) {
				ck.errorf(sp.Path.Pos, "E0026", "variant `%s` does not have a field named `%s`", fullName, f.Name)
			} else {
				mentionedIdx[idx] = true
			}
		}
		if !sp.Rest && !isNonEx {
			for i := range keptFields {
				if !mentionedIdx[i] {
					ck.errorf(sp.Path.Pos, "E0027", "pattern does not mention field `%d`", i)
					break
				}
			}
		}
	case syntax.NamedFields:
		validFields := map[string]bool{}
		for _, fld := range keptFields {
			validFields[fld.Name] = true
		}
		mentioned := map[string]bool{}
		for _, f := range sp.Fields {
			if !ck.in.cfgAttrs(f.Attrs) {
				continue
			}
			if !validFields[f.Name] {
				ck.errorf(sp.Path.Pos, "E0026", "struct `%s` does not have a field named `%s`", fullName, f.Name)
			} else {
				mentioned[f.Name] = true
			}
		}
		if !sp.Rest && !isNonEx {
			for _, fld := range keptFields {
				if !mentioned[fld.Name] {
					ck.errorf(sp.Path.Pos, "E0027", "pattern does not mention field `%s`", fld.Name)
					break
				}
			}
		}
	}
}

func (ck *checker) ltCheckTupleStructPat(tsp *syntax.TupleStructPat, ctx *ltFnCtx) {
	for _, el := range tsp.Elems {
		ck.ltCheckPat(el, ctx, "", -1, false, true)
	}
	if tsp.Path == nil || tsp.Path.QSelf != nil || len(tsp.Path.Segments) == 0 {
		return
	}
	// E0532: `Box(...)` from std prelude has private fields.
	if !tsp.Path.Global && len(tsp.Path.Segments) == 1 && tsp.Path.Segments[0].Name == "Box" {
		if ctx.scope.lookupStruct("Box") == nil && !ctx.scope.uses["Box"] {
			ck.errorf(tsp.Path.Pos, "E0532", "cannot match against a tuple struct which contains private fields")
			return
		}
	}
	// Resolve local struct or enum variant for E0023 (arity mismatch).
	fullName, kind, fields, _, _, found := ck.ltResolveStructOrVariant(tsp.Path, ctx)
	if found && kind == syntax.TupleFields {
		keptCount := 0
		for _, fld := range fields {
			if ck.in.cfgAttrs(fld.Attrs) {
				keptCount++
			}
		}
		hasRest := false
		nonRest := 0
		for _, el := range tsp.Elems {
			if ltIsRestPat(el) {
				hasRest = true
			} else {
				nonRest++
			}
		}
		if (!hasRest && nonRest != keptCount) || (hasRest && nonRest > keptCount) {
			ck.errorf(tsp.Path.Pos, "E0023", "this pattern has %d fields, but the corresponding tuple variant `%s` has %d", nonRest, fullName, keptCount)
		}
		return
	}
	// E0531: single-segment tuple struct/variant pattern not found in scope (closed module without glob/macros).
	if !found && !tsp.Path.Global && len(tsp.Path.Segments) == 1 && !ctx.scope.hasGlob && !ctx.scope.hasMacros && ck.closedCrate() {
		name := tsp.Path.Segments[0].Name
		if name == "Self" && (ctx.inImpl || ctx.inTrait) {
			return
		}
		if _, isPrelude := ltPreludeTupleVariants[name]; !isPrelude && !ctx.scope.uses[name] && ctx.scope.lookupStruct(name) == nil {
			// Double-check against interp's root module just in case.
			if ck.in.lookupName(ck.mod, name, nsValue) == nil && ck.in.lookupName(ck.mod, name, nsType) == nil {
				ck.errorf(tsp.Path.Pos, "E0531", "cannot find tuple struct or tuple variant `%s` in this scope", name)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 9. Recursive type through type aliases: E0072
// ---------------------------------------------------------------------------

func (ck *checker) ltCheckRecursiveAlias(f *syntax.File) {
	// Collect structs and type aliases per module (and root).
	allStructs := map[string]*syntax.StructItem{}
	allAliases := map[string]*syntax.TypeAliasItem{}
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.StructItem:
			if _, exists := allStructs[x.Name]; !exists {
				allStructs[x.Name] = x
			}
		case *syntax.TypeAliasItem:
			if x.Type != nil {
				if _, exists := allAliases[x.Name]; !exists {
					allAliases[x.Name] = x
				}
			}
		}
		return true
	})
	if len(allAliases) == 0 {
		return
	}
	// For each struct S, expand by-value fields through aliases and transparent/wrapper structs
	// (like `SendPacket<T> { p: T }`) to see if S reaches S without indirection.
	for name, st := range allStructs {
		if len(st.Generics.Params) > 0 || st.Union {
			continue
		}
		visited := map[string]bool{}
		steps := 0
		var reaches func(t syntax.Type, subst map[string]syntax.Type, depth int) bool
		reaches = func(t syntax.Type, subst map[string]syntax.Type, depth int) bool {
			steps++
			if t == nil || depth > 14 || steps > 200 {
				return false
			}
			switch x := unparenType(t).(type) {
			case *syntax.RefType, *syntax.PtrType, *syntax.FnPtrType, *syntax.SliceType, *syntax.DynTraitType:
				return false // indirection breaks recursion
			case *syntax.TupleType:
				for _, el := range x.Elems {
					if reaches(el, subst, depth+1) {
						return true
					}
				}
			case *syntax.ArrayType:
				return reaches(x.Elem, subst, depth+1)
			case *syntax.PathType:
				if x.Path == nil || x.Path.QSelf != nil || x.Path.Global || len(x.Path.Segments) != 1 {
					return false
				}
				seg := x.Path.Segments[0]
				tn := seg.Name
				if sub, ok := subst[tn]; ok {
					return reaches(sub, nil, depth+1)
				}
				if tn == name {
					return true
				}
				// Known indirection types in std.
				switch tn {
				case "Box", "Vec", "Rc", "Arc", "PhantomData", "NonNull", "Unique", "Weak", "Cow":
					return false
				}
				if al, ok := allAliases[tn]; ok && al.Type != nil {
					key := "A:" + tn
					if visited[key] {
						return false
					}
					visited[key] = true
					res := reaches(al.Type, nil, depth+1)
					delete(visited, key)
					return res
				}
				if dst, ok := allStructs[tn]; ok && !dst.Union {
					newSubst := map[string]syntax.Type{}
					if seg.Args != nil {
						argIdx := 0
						for _, gp := range dst.Generics.Params {
							if gp.Kind == syntax.TypeParam {
								for argIdx < len(seg.Args.Args) && seg.Args.Args[argIdx].Type == nil {
									argIdx++
								}
								if argIdx < len(seg.Args.Args) {
									newSubst[gp.Name] = seg.Args.Args[argIdx].Type
									argIdx++
								}
							}
						}
					}
					for _, fld := range dst.Fields {
						if ck.in.cfgAttrs(fld.Attrs) && reaches(fld.Type, newSubst, depth+1) {
							return true
						}
					}
				}
			}
			return false
		}
		for _, fld := range st.Fields {
			if ck.in.cfgAttrs(fld.Attrs) && reaches(fld.Type, nil, 0) {
				pos := st.NamePos
				if pos.Line == 0 {
					pos = st.Pos
				}
				ck.errorf(pos, "E0072", "recursive type `%s` has infinite size", name)
				break
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 10. Impls, Traits, Coherence, Drop:
//     E0117, E0184, E0197, E0199, E0200, E0206, E0321, E0366, E0367,
//     E0371, E0390, E0438, E0592, E0751
// ---------------------------------------------------------------------------

var ltStdUnsafeTraits = map[string]bool{
	"Send":        true,
	"Sync":        true,
	"GlobalAlloc": true,
}

var ltStdForeignTraits = map[string]bool{
	"Copy": true, "Clone": true, "Drop": true, "Default": true,
	"Debug": true, "Display": true, "PartialEq": true, "Eq": true,
	"PartialOrd": true, "Ord": true, "Hash": true, "From": true,
	"Into": true, "TryFrom": true, "TryInto": true, "AsRef": true,
	"AsMut": true, "Deref": true, "DerefMut": true, "Index": true,
	"IndexMut": true, "Iterator": true, "IntoIterator": true,
	"Add": true, "Sub": true, "Mul": true, "Div": true, "Rem": true,
	"Neg": true, "Not": true, "BitAnd": true, "BitOr": true, "BitXor": true,
	"Shl": true, "Shr": true, "Send": true, "Sync": true, "Unpin": true,
	"Fn": true, "FnMut": true, "FnOnce": true, "Future": true,
	"Error": true, "Read": true, "Write": true, "FromStr": true,
}

func ltHasLangItemsOrRustcFeature(f *syntax.File) bool {
	for _, a := range f.Attrs {
		if a.Path != "feature" {
			continue
		}
		_, list, isList, _, _ := attrForm(a.Tokens)
		if !isList {
			continue
		}
		for _, it := range list {
			if len(it) == 1 {
				switch it[0].Text {
				case "lang_items", "rustc_attrs", "no_core", "fundamental", "inherent_associated_types":
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) ltCheckImplsAndTraits(f *syntax.File) {
	skipInherentPrim := ltHasLangItemsOrRustcFeature(f)

	// Index local traits, structs, enums, and Copy/Drop impls per module scope.
	localTraits := map[string]*syntax.TraitItem{}
	localStructs := map[string]*syntax.StructItem{}
	localEnums := map[string]*syntax.EnumItem{}
	copyTypes := map[string]syntax.Pos{}
	dropTypes := map[string]syntax.Pos{}
	var allImpls []*syntax.ImplItem

	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.FnItem:
			return false // do not mix function-local structs/impls with module-level types for E0184
		case *syntax.TraitItem:
			if _, exists := localTraits[x.Name]; !exists {
				localTraits[x.Name] = x
			}
			// E0438: `const _: ...` inside trait.
			for _, sub := range x.Items {
				if c, ok := sub.(*syntax.ConstItem); ok && ck.in.cfgAttrs(c.Attrs) && c.Name == "_" {
					ck.errorf(c.Pos, "E0438", "`const` items in this context need a name")
				}
			}
		case *syntax.StructItem:
			if _, exists := localStructs[x.Name]; !exists {
				localStructs[x.Name] = x
			}
			if ltDerivesTrait(x.Attrs, "Copy") {
				pos := x.NamePos
				if pos.Line == 0 {
					pos = x.Pos
				}
				copyTypes[x.Name] = pos
			}
		case *syntax.EnumItem:
			if _, exists := localEnums[x.Name]; !exists {
				localEnums[x.Name] = x
			}
			if ltDerivesTrait(x.Attrs, "Copy") {
				pos := x.NamePos
				if pos.Line == 0 {
					pos = x.Pos
				}
				copyTypes[x.Name] = pos
			}
		case *syntax.ImplItem:
			allImpls = append(allImpls, x)
			if x.Trait != nil && !x.Negative && len(x.Trait.Segments) > 0 {
				trName := x.Trait.Segments[len(x.Trait.Segments)-1].Name
				if trName == "Copy" {
					if sn := ltSimpleTypeName(x.SelfTy); sn != "" {
						copyTypes[sn] = x.Pos
					}
				} else if trName == "Drop" {
					if sn := ltSimpleTypeName(x.SelfTy); sn != "" {
						dropTypes[sn] = x.Pos
					}
				}
			}
		}
		return true
	})

	// E0184: type implements both Copy and Drop.
	for name, copyPos := range copyTypes {
		if _, hasDrop := dropTypes[name]; hasDrop {
			ck.errorf(copyPos, "E0184", "the trait `Copy` cannot be implemented for this type; the type has a destructor")
		}
	}

	// Build transitive supertraits map for local traits (for E0371).
	superTraitsOf := func(trName string) map[string]bool {
		res := map[string]bool{trName: true}
		queue := []string{trName}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			tr := localTraits[cur]
			if tr == nil {
				continue
			}
			for _, b := range tr.Supertraits {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					sn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
					if !res[sn] {
						res[sn] = true
						queue = append(queue, sn)
					}
				}
			}
		}
		return res
	}

	// Check each ImplItem.
	for _, im := range allImpls {
		selfTy := unparenType(im.SelfTy)
		if im.Trait == nil {
			// Inherent impl.
			if im.Unsafe {
				pos := im.Pos
				if pt, ok := selfTy.(*syntax.PathType); ok && pt.Path != nil {
					pos = pt.Path.Pos
				}
				ck.errorf(pos, "E0197", "inherent impls cannot be unsafe")
			}
			if !skipInherentPrim && ltIsInherentForbiddenType(selfTy) {
				ck.errorf(im.Pos, "E0390", "cannot define inherent `impl` for primitive types")
			}
			continue
		}

		// Trait impl.
		for _, sub := range im.Items {
			if c, ok := sub.(*syntax.ConstItem); ok && ck.in.cfgAttrs(c.Attrs) && c.Name == "_" {
				ck.errorf(c.Pos, "E0438", "const `_` is not a member of trait")
			}
		}

		if len(im.Trait.Segments) == 0 {
			continue
		}
		trName := im.Trait.Segments[len(im.Trait.Segments)-1].Name
		isExplicitStd := len(im.Trait.Segments) >= 2 && (im.Trait.Segments[0].Name == "std" || im.Trait.Segments[0].Name == "core" || im.Trait.Segments[0].Name == "alloc" || im.Trait.Segments[0].Name == "fmt" || im.Trait.Segments[0].Name == "marker" || im.Trait.Segments[0].Name == "ops")
		localTr := localTraits[trName]
		isForeignTr := isExplicitStd || (localTr == nil && ltStdForeignTraits[trName])

		// E0199 / E0200: unsafe trait impl safety mismatch.
		if !im.Negative {
			if localTr != nil {
				if localTr.Unsafe && !im.Unsafe {
					ck.errorf(im.Pos, "E0200", "the trait `%s` requires an `unsafe impl` declaration", trName)
				} else if !localTr.Unsafe && im.Unsafe {
					ck.errorf(im.Pos, "E0199", "implementing the trait `%s` is not unsafe", trName)
				}
			} else if ltStdUnsafeTraits[trName] && !im.Unsafe {
				ck.errorf(im.Pos, "E0200", "the trait `%s` requires an `unsafe impl` declaration", trName)
			}
		}

		// E0206: `impl Copy for <non-ADT>` (e.g. `&mut T`, `&T`, fn ptr, tuple, array).
		if trName == "Copy" && isForeignTr && !im.Negative {
			switch selfTy.(type) {
			case *syntax.RefType, *syntax.TupleType, *syntax.ArrayType, *syntax.SliceType, *syntax.FnPtrType:
				ck.errorf(im.Pos, "E0206", "the trait `Copy` cannot be implemented for this type")
			}
		}

		// E0751: positive impl of Clone for &mut Local or DerefMut for &Local.
		if !im.Negative && isForeignTr {
			if rt, ok := selfTy.(*syntax.RefType); ok {
				if trName == "Clone" && rt.Mut {
					ck.errorf(im.Pos, "E0751", "found both positive and negative implementation of trait `Clone`")
				} else if trName == "DerefMut" && !rt.Mut {
					ck.errorf(im.Pos, "E0751", "found both positive and negative implementation of trait `DerefMut`")
				}
			}
		}

		// E0117: orphan rule — foreign trait (with no type args) on primitive type or raw pointer.
		if isForeignTr && !skipInherentPrim && !ltPathHasTypeArg(im.Trait) {
			switch x := selfTy.(type) {
			case *syntax.PtrType:
				ck.errorf(im.Pos, "E0117", "only traits defined in the current crate can be implemented for arbitrary types")
			case *syntax.PathType:
				if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && ltBuiltinTypes[x.Path.Segments[0].Name] {
					ck.errorf(im.Pos, "E0117", "only traits defined in the current crate can be implemented for primitive types")
				}
			}
		}

		// E0371 & E0321: trait impl for `dyn Trait`.
		if dt, ok := selfTy.(*syntax.DynTraitType); ok && !im.Negative {
			if trName == "Unpin" && isForeignTr {
				ck.errorf(im.Pos, "E0321", "cross-crate traits with a default impl, like `Unpin`, can only be implemented for a struct/enum type")
			}
			for _, b := range dt.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					objTr := b.Trait.Segments[len(b.Trait.Segments)-1].Name
					if objTr == trName || superTraitsOf(objTr)[trName] {
						ck.errorf(im.Pos, "E0371", "the object type automatically implements the trait `%s`", trName)
						break
					}
				}
			}
		}

		// E0366 & E0367: Drop impl specialization / extra bounds.
		if trName == "Drop" && isForeignTr && !im.Negative {
			ck.ltCheckDropImpl(im, localStructs, localEnums)
		}
	}

	// E0592: overlapping inherent impls defining the same method name.
	ck.ltCheckOverlappingInherentImpls(f)
}

func ltDerivesTrait(attrs []syntax.Attr, name string) bool {
	_, ok := ltDeriveTraitPos(attrs, name)
	return ok
}

func ltDeriveTraitPos(attrs []syntax.Attr, name string) (syntax.Pos, bool) {
	for _, a := range attrs {
		if a.Path != "derive" {
			continue
		}
		_, list, isList, _, _ := attrForm(a.Tokens)
		if !isList {
			continue
		}
		for _, item := range list {
			if len(item) > 0 && item[len(item)-1].Kind == syntax.Ident && item[len(item)-1].Text == name {
				return item[0].Pos, true
			}
		}
	}
	return syntax.Pos{}, false
}

func ltIsInherentForbiddenType(t syntax.Type) bool {
	switch x := unparenType(t).(type) {
	case *syntax.PtrType, *syntax.FnPtrType, *syntax.TupleType, *syntax.SliceType, *syntax.ArrayType, *syntax.RefType, *syntax.NeverType:
		return true
	case *syntax.PathType:
		if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 1 && ltBuiltinTypes[x.Path.Segments[0].Name] {
			return true
		}
	}
	return false
}

func (ck *checker) ltCheckDropImpl(im *syntax.ImplItem, structs map[string]*syntax.StructItem, enums map[string]*syntax.EnumItem) {
	pt, ok := unparenType(im.SelfTy).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) == 0 {
		return
	}
	seg := pt.Path.Segments[len(pt.Path.Segments)-1]
	var defGenerics *syntax.Generics
	defHasRefField := false
	if st, ok := structs[seg.Name]; ok {
		defGenerics = &st.Generics
	} else if en, ok := enums[seg.Name]; ok {
		defGenerics = &en.Generics
	} else {
		return
	}
	for _, gp := range defGenerics.Params {
		if gp.Kind == syntax.LifetimeParam {
			defHasRefField = true
			break
		}
	}
	implTyParams := map[string]bool{}
	implConstParams := map[string]bool{}
	implLtParams := map[string]bool{}
	for _, gp := range im.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			implTyParams[gp.Name] = true
		} else if gp.Kind == syntax.ConstParam {
			implConstParams[gp.Name] = true
		} else if gp.Kind == syntax.LifetimeParam {
			implLtParams[gp.Name] = true
		}
	}
	// Check E0366: specialized type/lifetime arguments in SelfTy.
	if seg.Args != nil {
		seenTyArg := map[string]bool{}
		seenLtArg := map[string]bool{}
		for _, arg := range seg.Args.Args {
			if arg.Lifetime != "" {
				if arg.Lifetime == "'_" {
					continue
				}
				if arg.Lifetime == "'static" || seenLtArg[arg.Lifetime] {
					ck.errorf(im.Pos, "E0366", "`Drop` impls cannot be specialized")
					return
				}
				seenLtArg[arg.Lifetime] = true
			} else if arg.Type != nil {
				at := unparenType(arg.Type)
				if apt, ok := at.(*syntax.PathType); ok && apt.Path != nil && apt.Path.QSelf == nil && len(apt.Path.Segments) == 1 && (implTyParams[apt.Path.Segments[0].Name] || implConstParams[apt.Path.Segments[0].Name]) {
					pn := apt.Path.Segments[0].Name
					if seenTyArg[pn] {
						ck.errorf(im.Pos, "E0366", "`Drop` impls cannot be specialized")
						return
					}
					seenTyArg[pn] = true
				} else {
					// Concrete type argument (like `List<i32>` or `Foo<Box<T>>`)!
					ck.errorf(im.Pos, "E0366", "`Drop` impls cannot be specialized")
					return
				}
			}
		}
	}
	// Check E0367: Drop impl has bounds (trait bounds / assoc-type equality / lifetime outlives) not on def.
	// Map impl param name -> def param index.
	implToDefIdx := map[string]int{}
	if seg.Args != nil {
		ti := 0
		for _, arg := range seg.Args.Args {
			if arg.Type != nil {
				if apt, ok := unparenType(arg.Type).(*syntax.PathType); ok && apt.Path != nil && len(apt.Path.Segments) == 1 {
					implToDefIdx[apt.Path.Segments[0].Name] = ti
				}
				ti++
			}
		}
	}
	defBoundsForIdx := func(idx int) map[string]bool {
		out := map[string]bool{}
		ti := 0
		var defParamName string
		for _, gp := range defGenerics.Params {
			if gp.Kind == syntax.TypeParam {
				if ti == idx {
					defParamName = gp.Name
					for _, b := range gp.Bounds {
						if k := ltBoundKey(b); k != "" {
							out[k] = true
						}
					}
				}
				ti++
			}
		}
		if defParamName != "" {
			for _, wp := range defGenerics.Where {
				if ltSimpleTypeName(wp.Type) == defParamName {
					for _, b := range wp.Bounds {
						if k := ltBoundKey(b); k != "" {
							out[k] = true
						}
					}
				}
			}
		}
		return out
	}
	checkBounds := func(paramName string, bounds []syntax.Bound) {
		idx, ok := implToDefIdx[paramName]
		if !ok {
			return
		}
		defB := defBoundsForIdx(idx)
		for _, b := range bounds {
			k := ltBoundKey(b)
			if k == "" || k == "Sized" || k == "?Sized" {
				continue
			}
			// Implied outlives from `&'a ...` fields on the struct allow `T: 'a` on `impl Drop`.
			if b.Lifetime != "" && b.Lifetime != "'static" && defHasRefField {
				continue
			}
			// If bound has assoc-type equality `Assoc = U` where `U` is a fresh impl param NOT in SelfTy, skip.
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if seg.Args != nil {
					onlyFreshAssoc := false
					for _, ga := range seg.Args.Args {
						if ga.AssocName != "" && ga.Type != nil {
							an := ltSimpleTypeName(ga.Type)
							if an != "" && implTyParams[an] {
								if _, inSelf := implToDefIdx[an]; !inSelf {
									onlyFreshAssoc = true
								}
							}
						}
					}
					if onlyFreshAssoc && defB[seg.Name] {
						continue
					}
				}
			}
			if !defB[k] {
				ck.errorf(im.Pos, "E0367", "`Drop` impl requires `%s: %s` but the struct it is implemented for does not", paramName, k)
				return
			}
		}
	}
	for _, gp := range im.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			checkBounds(gp.Name, gp.Bounds)
		} else if gp.Kind == syntax.LifetimeParam && len(gp.Bounds) > 0 {
			// Check if def had any lifetime outlives bounds; if def has none, E0367.
			defHasLtBound := false
			for _, dgp := range defGenerics.Params {
				if dgp.Kind == syntax.LifetimeParam && len(dgp.Bounds) > 0 {
					defHasLtBound = true
				}
			}
			for _, wp := range defGenerics.Where {
				if wp.Lifetime != "" && len(wp.Bounds) > 0 {
					defHasLtBound = true
				}
			}
			if !defHasLtBound {
				ck.errorf(im.Pos, "E0367", "`Drop` impl requires lifetime bounds not required by the struct")
				return
			}
		}
	}
	for _, wp := range im.Generics.Where {
		if pn := ltSimpleTypeName(wp.Type); pn != "" && implTyParams[pn] {
			checkBounds(pn, wp.Bounds)
		}
	}
}

func ltBoundKey(b syntax.Bound) string {
	if b.Lifetime != "" {
		if b.Lifetime == "use" {
			return ""
		}
		return b.Lifetime
	}
	if b.Trait == nil || len(b.Trait.Segments) == 0 {
		return ""
	}
	seg := b.Trait.Segments[len(b.Trait.Segments)-1]
	name := seg.Name
	if b.Maybe {
		name = "?" + name
	}
	if seg.Args != nil {
		for _, a := range seg.Args.Args {
			if a.AssocName != "" {
				name += "<" + a.AssocName + "=...>"
			}
		}
	}
	return name
}

func (ck *checker) ltCheckOverlappingInherentImpls(f *syntax.File) {
	// Walk per module so distinct modules don't collide.
	var walkMod func(items []syntax.Item)
	walkMod = func(items []syntax.Item) {
		type inhEntry struct {
			im          *syntax.ImplItem
			params      map[string]bool
			constParams map[string]bool
			args        []syntax.Type
			constArgs   []string
			fns         map[string]syntax.Pos
		}
		byType := map[string][]inhEntry{}
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					walkMod(x.Items)
				}
			case *syntax.ImplItem:
				if x.Trait != nil {
					continue
				}
				pt, ok := unparenType(x.SelfTy).(*syntax.PathType)
				if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 1 {
					continue
				}
				seg := pt.Path.Segments[0]
				params := map[string]bool{}
				constParams := map[string]bool{}
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam {
						params[gp.Name] = true
					} else if gp.Kind == syntax.ConstParam {
						constParams[gp.Name] = true
					}
				}
				var args []syntax.Type
				var constArgs []string
				if seg.Args != nil {
					for _, a := range seg.Args.Args {
						if a.Type != nil {
							args = append(args, a.Type)
						} else if a.Const != nil {
							constArgs = append(constArgs, ltConstArgKey(a.Const, constParams))
						}
					}
				}
				fns := map[string]syntax.Pos{}
				for _, sub := range x.Items {
					if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
						fns[fn.Name] = fn.Pos
					}
				}
				if len(fns) > 0 {
					byType[seg.Name] = append(byType[seg.Name], inhEntry{im: x, params: params, constParams: constParams, args: args, constArgs: constArgs, fns: fns})
				}
			}
		}
		for _, entries := range byType {
			if len(entries) < 2 {
				continue
			}
			for i := 0; i < len(entries); i++ {
				for j := i + 1; j < len(entries); j++ {
					a, b := entries[i], entries[j]
					if len(a.args) != len(b.args) || len(a.constArgs) != len(b.constArgs) {
						continue
					}
					if !ltTypeListsMayOverlap(a.args, a.params, b.args, b.params) {
						continue
					}
					constOverlap := true
					for k := range a.constArgs {
						ca, cb := a.constArgs[k], b.constArgs[k]
						if ca != "" && cb != "" && ca != cb {
							constOverlap = false
							break
						}
					}
					if !constOverlap {
						continue
					}
					for fnName, pos := range a.fns {
						if _, dup := b.fns[fnName]; dup {
							ck.errorf(pos, "E0592", "duplicate definitions with name `%s`", fnName)
						}
					}
				}
			}
		}
	}
	walkMod(f.Items)
}

func ltConstArgKey(e syntax.Expr, constParams map[string]bool) string {
	switch x := unparenExpr(e).(type) {
	case *syntax.LitExpr:
		if x.Text != "" {
			return "L:" + x.Text
		}
		if x.Val != "" {
			return "S:" + x.Val
		}
		if x.Kind == syntax.LitBool {
			if x.Bool {
				return "B:true"
			}
			return "B:false"
		}
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) == 1 {
			if constParams[x.Path.Segments[0].Name] {
				return "" // wildcard const generic parameter
			}
			return "P:" + x.Path.Segments[0].Name
		}
	}
	return ""
}

func ltTypeListsMayOverlap(a []syntax.Type, pa map[string]bool, b []syntax.Type, pb map[string]bool) bool {
	for i := range a {
		if !ltTypesMayOverlap(a[i], pa, b[i], pb) {
			return false
		}
	}
	return true
}

func ltTypesMayOverlap(ta syntax.Type, pa map[string]bool, tb syntax.Type, pb map[string]bool) bool {
	ta = unparenType(ta)
	tb = unparenType(tb)
	if ta == nil || tb == nil {
		return true
	}
	// If either side is a bare generic type parameter, it can unify with the other side!
	if pta, ok := ta.(*syntax.PathType); ok && pta.Path != nil && pta.Path.QSelf == nil && len(pta.Path.Segments) == 1 && pa[pta.Path.Segments[0].Name] {
		return true
	}
	if ptb, ok := tb.(*syntax.PathType); ok && ptb.Path != nil && ptb.Path.QSelf == nil && len(ptb.Path.Segments) == 1 && pb[ptb.Path.Segments[0].Name] {
		return true
	}
	switch x := ta.(type) {
	case *syntax.PathType:
		y, ok := tb.(*syntax.PathType)
		if !ok || x.Path == nil || y.Path == nil || len(x.Path.Segments) == 0 || len(y.Path.Segments) == 0 {
			return false
		}
		sx := x.Path.Segments[len(x.Path.Segments)-1]
		sy := y.Path.Segments[len(y.Path.Segments)-1]
		if sx.Name != sy.Name {
			return false
		}
		var ax, ay []syntax.Type
		if sx.Args != nil {
			for _, g := range sx.Args.Args {
				if g.Type != nil {
					ax = append(ax, g.Type)
				}
			}
		}
		if sy.Args != nil {
			for _, g := range sy.Args.Args {
				if g.Type != nil {
					ay = append(ay, g.Type)
				}
			}
		}
		if len(ax) != len(ay) {
			return false
		}
		return ltTypeListsMayOverlap(ax, pa, ay, pb)
	case *syntax.RefType:
		y, ok := tb.(*syntax.RefType)
		if !ok || x.Mut != y.Mut {
			return false
		}
		return ltTypesMayOverlap(x.Elem, pa, y.Elem, pb)
	case *syntax.TupleType:
		y, ok := tb.(*syntax.TupleType)
		if !ok || len(x.Elems) != len(y.Elems) {
			return false
		}
		return ltTypeListsMayOverlap(x.Elems, pa, y.Elems, pb)
	}
	return false
}

// ---------------------------------------------------------------------------
// 11. Generics, Self, Impl Trait, Precise Capturing, Assoc Types, Derive:
//     E0053, E0221, E0224, E0262, E0401, E0403, E0411, E0562, E0581,
//     E0666, E0719, E0735, E0770, E0777, E0799, E0800
// ---------------------------------------------------------------------------

func (ck *checker) ltCheckGenericsSelfAndImplTrait(f *syntax.File) {
	// Index local traits and their associated types (for E0221).
	traitAssocTys := map[string]map[string]bool{
		"FromStr": {"Err": true},
	}
	traitSupers := map[string][]string{}
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		if tr, ok := n.(*syntax.TraitItem); ok {
			m := map[string]bool{}
			for _, sub := range tr.Items {
				if ta, ok := sub.(*syntax.TypeAliasItem); ok && ck.in.cfgAttrs(ta.Attrs) {
					m[ta.Name] = true
				}
			}
			traitAssocTys[tr.Name] = m
			for _, b := range tr.Supertraits {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					traitSupers[tr.Name] = append(traitSupers[tr.Name], b.Trait.Segments[len(b.Trait.Segments)-1].Name)
				}
			}
		}
		return true
	})

	// Global AST checks: E0262, E0735, E0770, E0719, E0224, E0581, E0777, E0666, E0562.
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.StructItem:
			ck.ltCheckDeriveLiterals(x.Attrs)
			ck.ltCheckGenericsNode(&x.Generics, true, true)
		case *syntax.EnumItem:
			ck.ltCheckDeriveLiterals(x.Attrs)
			ck.ltCheckGenericsNode(&x.Generics, true, true)
		case *syntax.TypeAliasItem:
			ck.ltCheckGenericsNode(&x.Generics, true, true)
		case *syntax.FnItem:
			ck.ltCheckGenericsNode(&x.Sig.Generics, false, false)
		case *syntax.ImplItem:
			ck.ltCheckGenericsNode(&x.Generics, false, false)
		case *syntax.TraitItem:
			ck.ltCheckGenericsNode(&x.Generics, false, false)
		case *syntax.WherePredicate:
			for _, lt := range x.ForLifetimes {
				if lt == "'static" {
					ck.errorf(x.ForTyPos, "E0262", "invalid lifetime parameter name: `'static`")
				}
			}
		case *syntax.Bound:
			for _, lt := range x.ForLifetimes {
				if lt == "'static" {
					ck.errorf(x.ForTyPos, "E0262", "invalid lifetime parameter name: `'static`")
				}
			}
		case *syntax.FnPtrType:
			for _, lt := range x.ForLifetimes {
				if lt == "'static" {
					ck.errorf(x.Pos, "E0262", "invalid lifetime parameter name: `'static`")
				}
			}
			// E0581: for<'a> fn(...) -> ... where 'a appears in Ret but not in any Param.
			if len(x.ForLifetimes) > 0 && x.Ret != nil {
				for _, lt := range x.ForLifetimes {
					if ltTypeMentionsLifetime(x.Ret, lt) {
						inParam := false
						for _, pt := range x.Params {
							if ltTypeMentionsLifetime(pt, lt) {
								inParam = true
								break
							}
						}
						if !inParam {
							pos := x.Pos
							if rt, ok := unparenType(x.Ret).(*syntax.RefType); ok && rt.Pos.Line > 0 {
								pos = rt.Pos
							}
							ck.errorf(pos, "E0581", "return type references lifetime `%s`, which is not constrained by the fn input types", lt)
						}
					}
				}
			}
		case *syntax.ClosureExpr:
			for _, lt := range x.BinderNames {
				if lt == "'static" {
					ck.errorf(x.BinderPos, "E0262", "invalid lifetime parameter name: `'static`")
				}
			}
		case *syntax.GenericArgs:
			// E0719: duplicate associated type binding in same angle brackets.
			seenAssoc := map[string]bool{}
			for _, ga := range x.Args {
				if ga.AssocName != "" && ga.Type != nil {
					if seenAssoc[ga.AssocName] {
						ck.errorf(ga.AssocPos, "E0719", "the value of the associated type `%s` is already specified", ga.AssocName)
					}
					seenAssoc[ga.AssocName] = true
				}
			}
		case *syntax.DynTraitType:
			// E0224: at least one trait is required for an object type (`dyn 'static`).
			if !x.Bare {
				hasTrait := false
				for _, b := range x.Bounds {
					if b.Trait != nil {
						hasTrait = true
						break
					}
				}
				if !hasTrait && len(x.Bounds) > 0 {
					ck.errorf(x.Pos, "E0224", "at least one trait is required for an object type")
				}
			}
		case *syntax.ImplTraitType:
			// E0666: nested `impl Trait` as a direct generic type argument of an outer `impl Trait`
			// (e.g. `impl Foo<impl Bar>`), NOT inside an associated type binding (`Item = impl Bar`) or fn return (`Fn() -> impl Bar`).
			for _, b := range x.Bounds {
				if b.Trait == nil {
					continue
				}
				for _, seg := range b.Trait.Segments {
					if seg.Args == nil || seg.Args.Paren {
						continue
					}
					for _, ga := range seg.Args.Args {
						if ga.AssocName != "" || ga.Type == nil {
							continue
						}
						visitSyntax(ga.Type, func(sub any) bool {
							if nested, ok := sub.(*syntax.ImplTraitType); ok {
								ck.errorf(nested.Pos, "E0666", "nested `impl Trait` is not allowed")
								return false
							}
							return true
						})
					}
				}
			}
		case *syntax.Path:
			// E0562: `impl Trait` inside qualified path (`<() as Quux<impl Bar>>::Assoc`).
			if x.QSelf != nil {
				visitSyntax(x.QSelf, func(sub any) bool {
					if it, ok := sub.(*syntax.ImplTraitType); ok {
						ck.errorf(it.Pos, "E0562", "`impl Trait` is not allowed in paths")
						return false
					}
					return true
				})
				if x.QTrait != nil {
					visitSyntax(x.QTrait, func(sub any) bool {
						if it, ok := sub.(*syntax.ImplTraitType); ok {
							ck.errorf(it.Pos, "E0562", "`impl Trait` is not allowed in paths")
							return false
						}
						return true
					})
				}
			}
		}
		return true
	})

	// Scoped walk for E0403, E0401, E0411, E0053, E0799, E0800, E0221.
	rootScope := newLtModScope(nil)
	ck.ltPopulateScope(rootScope, f.Items)

	var walkScoped func(items []syntax.Item, sc *ltModScope, selfCtx string, outerTyConst map[string]bool, outerLts map[string]bool)
	// selfCtx: "" (no Self), "impl", "trait", "adt"
	walkScoped = func(items []syntax.Item, sc *ltModScope, selfCtx string, outerTyConst map[string]bool, outerLts map[string]bool) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					sub := newLtModScope(nil)
					ck.ltPopulateScope(sub, x.Items)
					walkScoped(x.Items, sub, "", nil, nil)
				}
			case *syntax.TypeAliasItem:
				if selfCtx == "" {
					// E0411: bare `Self` in top-level type alias (`Self::X` is E0433).
					ck.ltCheckForbiddenSelfTypesOnly(x.Type, "E0411", "cannot find type `Self` in this scope")
				} else {
					// E0403: associated type shadowing enclosing impl/trait generic param.
					for _, gp := range x.Generics.Params {
						if (gp.Kind == syntax.TypeParam || gp.Kind == syntax.ConstParam) && outerTyConst[gp.Name] {
							ck.errorf(gp.Pos, "E0403", "the name `%s` is already used for a generic parameter in this item's generic parameters", gp.Name)
						}
					}
				}
			case *syntax.ImplItem:
				imTyConst := copyStrBoolMap(outerTyConst)
				imLts := copyStrBoolMap(outerLts)
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam || gp.Kind == syntax.ConstParam {
						imTyConst[gp.Name] = true
					} else if gp.Kind == syntax.LifetimeParam {
						imLts[gp.Name] = true
					}
				}
				walkScoped(x.Items, sc, "impl", imTyConst, imLts)
				// Check E0053 for `const N: Self` inside trait impl methods.
				if x.Trait != nil {
					for _, sub := range x.Items {
						if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
							for _, gp := range fn.Sig.Generics.Params {
								if gp.Kind == syntax.ConstParam && ltTypeContainsSelf(gp.Type) {
									ck.errorf(gp.Pos, "E0053", "cannot use `Self` in const parameter type")
								}
							}
						}
					}
				}
			case *syntax.TraitItem:
				trTyConst := copyStrBoolMap(outerTyConst)
				trLts := copyStrBoolMap(outerLts)
				for _, gp := range x.Generics.Params {
					if gp.Kind == syntax.TypeParam || gp.Kind == syntax.ConstParam {
						trTyConst[gp.Name] = true
					} else if gp.Kind == syntax.LifetimeParam {
						trLts[gp.Name] = true
					}
				}
				// E0221: `Self::Assoc` inside trait default method when both trait and supertrait define `type Assoc`.
				myAssocs := traitAssocTys[x.Name]
				if len(myAssocs) > 0 && len(traitSupers[x.Name]) > 0 {
					ambig := map[string]bool{}
					for aName := range myAssocs {
						for _, sup := range traitSupers[x.Name] {
							if sm := traitAssocTys[sup]; sm != nil && sm[aName] {
								ambig[aName] = true
							}
						}
					}
					if len(ambig) > 0 {
						for _, sub := range x.Items {
							if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) && fn.Body != nil {
								visitSyntax(fn.Body, func(n any) bool {
									if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 2 && pt.Path.Segments[0].Name == "Self" {
										if ambig[pt.Path.Segments[1].Name] {
											ck.errorf(pt.Path.Pos, "E0221", "ambiguous associated type `%s` in bounds of `Self`", pt.Path.Segments[1].Name)
										}
									}
									return true
								})
							}
						}
					}
				}
				walkScoped(x.Items, sc, "trait", trTyConst, trLts)
			case *syntax.FnItem:
				// E0403: method generic shadowing enclosing impl/trait generic.
				if selfCtx == "impl" || selfCtx == "trait" {
					for _, gp := range x.Sig.Generics.Params {
						if (gp.Kind == syntax.TypeParam || gp.Kind == syntax.ConstParam) && outerTyConst[gp.Name] {
							ck.errorf(gp.Pos, "E0403", "the name `%s` is already used for a generic parameter in this item's generic parameters", gp.Name)
						}
					}
				}
				// E0221: `T::Assoc` where T has >=2 trait bounds defining `type Assoc`.
				ck.ltCheckFnAmbigAssoc(x, traitAssocTys)
				// E0799 / E0800 / E0411: `use<...>` precise capturing bounds on return `impl Trait`.
				fnTyConst := copyStrBoolMap(outerTyConst)
				fnLts := copyStrBoolMap(outerLts)
				for _, gp := range x.Sig.Generics.Params {
					if gp.Kind == syntax.TypeParam || gp.Kind == syntax.ConstParam {
						fnTyConst[gp.Name] = true
					} else if gp.Kind == syntax.LifetimeParam {
						fnLts[gp.Name] = true
					}
				}
				fnParamNames := map[string]bool{}
				for _, p := range x.Sig.Params {
					if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
						fnParamNames[ip.Name] = true
					}
				}
				if x.Sig.Ret != nil {
					ck.ltCheckUseCaptureBounds(x.Sig.Ret, selfCtx, fnTyConst, fnLts, fnParamNames, sc)
				}
				// E0411: `Self` as a type outside any impl/trait/adt (`<Self>::foo`, `fn f(_: Self)`).
				if selfCtx == "" {
					ck.ltCheckForbiddenSelfTypesOnly(&x.Sig, "E0411", "cannot find type `Self` in this scope")
					if x.Body != nil {
						ck.ltCheckForbiddenSelfTypesOnly(x.Body, "E0411", "cannot find type `Self` in this scope")
					}
				} else if x.Body != nil {
					// E0401: nested `fn` or `const` inside an impl/trait method referencing `Self`!
					// Note: `Self(...)` value constructor in non-generic `impl` is only a warn-by-default lint;
					// `Self` as a type is always E0401, and `Self(...)` inside generic impl/trait is always E0401.
					outerGeneric := selfCtx == "trait" || len(outerTyConst) > 0 || len(outerLts) > 0
					ck.ltCheckNestedSelfE0401(x.Body, outerGeneric)
				}
			}
		}
	}
	walkScoped(f.Items, rootScope, "", nil, nil)
}

func (ck *checker) ltCheckDeriveLiterals(attrs []syntax.Attr) {
	for _, a := range attrs {
		if a.Path != "derive" {
			continue
		}
		_, list, isList, _, _ := attrForm(a.Tokens)
		if !isList {
			continue
		}
		for _, item := range list {
			if len(item) > 0 && isLit(item[0]) {
				ck.errorf(item[0].Pos, "E0777", "expected path to a trait, found literal")
			}
		}
	}
}

func (ck *checker) ltCheckGenericsNode(g *syntax.Generics, isTypeDecl bool, forbidSelfDefault bool) {
	if g == nil {
		return
	}
	paramNames := map[string]bool{}
	for _, gp := range g.Params {
		if gp.Kind == syntax.LifetimeParam {
			if gp.Name == "'static" {
				ck.errorf(gp.Pos, "E0262", "invalid lifetime parameter name: `'static`")
			}
		} else {
			paramNames[gp.Name] = true
		}
	}
	for _, gp := range g.Params {
		// E0735: generic parameter defaults on struct/enum/union/type cannot use `Self` (allowed on traits!).
		if forbidSelfDefault {
			if gp.Default != nil && ltTypeContainsSelf(gp.Default) {
				ck.errorf(gp.Pos, "E0735", "generic parameters cannot use `Self` in their defaults")
			}
			if gp.ConstDefault != nil && ltNodeContainsSelf(gp.ConstDefault) {
				ck.errorf(gp.Pos, "E0735", "generic parameters cannot use `Self` in their defaults")
			}
		}
		// E0770: const param type depends on another generic parameter.
		if gp.Kind == syntax.ConstParam && gp.Type != nil {
			if ltTypeMentionsGeneric(gp.Type, paramNames, paramNames) {
				ck.errorf(gp.Pos, "E0770", "the type of const parameters must not depend on other generic parameters")
			}
		}
		// E0562: `impl Trait` in struct/enum/union/type generic parameter bounds.
		if isTypeDecl {
			for _, b := range gp.Bounds {
				visitSyntax(b.Trait, func(sub any) bool {
					if it, ok := sub.(*syntax.ImplTraitType); ok {
						ck.errorf(it.Pos, "E0562", "`impl Trait` is not allowed in generics")
						return false
					}
					return true
				})
			}
		}
	}
	if isTypeDecl {
		for _, wp := range g.Where {
			for _, b := range wp.Bounds {
				visitSyntax(b.Trait, func(sub any) bool {
					if it, ok := sub.(*syntax.ImplTraitType); ok {
						ck.errorf(it.Pos, "E0562", "`impl Trait` is not allowed in generics")
						return false
					}
					return true
				})
			}
		}
	}
}

func ltTypeContainsSelf(t syntax.Type) bool {
	if t == nil {
		return false
	}
	return ltNodeContainsSelf(t)
}

func ltNodeContainsSelf(node any) bool {
	found := false
	visitSyntax(node, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.StructItem, *syntax.EnumItem, *syntax.ImplItem, *syntax.TraitItem:
			return false // inner item introduces its own Self
		case *syntax.Path:
			if x.QSelf == nil && !x.Global && len(x.Segments) > 0 && x.Segments[0].Name == "Self" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func ltTypeMentionsLifetime(t syntax.Type, lt string) bool {
	if t == nil {
		return false
	}
	found := false
	visitSyntax(t, func(n any) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.RefType:
			if x.Lifetime == lt {
				found = true
				return false
			}
		case *syntax.GenericArgs:
			for _, a := range x.Args {
				if a.Lifetime == lt {
					found = true
					return false
				}
			}
		case *syntax.Bound:
			if x.Lifetime == lt {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func (ck *checker) ltCheckForbiddenSelf(node any, code, msg string) {
	visitSyntax(node, func(n any) bool {
		switch x := n.(type) {
		case *syntax.StructItem, *syntax.EnumItem, *syntax.ImplItem, *syntax.TraitItem:
			return false // inner item establishes its own Self
		case *syntax.Path:
			if x.QSelf == nil && !x.Global && len(x.Segments) > 0 && x.Segments[0].Name == "Self" {
				ck.errorf(x.Pos, code, "%s", msg)
				return false
			}
		}
		return true
	})
}

func (ck *checker) ltCheckNestedSelfE0401(body *syntax.BlockExpr, outerGeneric bool) {
	visitSyntax(body, func(n any) bool {
		switch x := n.(type) {
		case *syntax.StructItem, *syntax.EnumItem, *syntax.ImplItem, *syntax.TraitItem:
			return false // inner type/impl/trait has its own Self
		case *syntax.FnItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			ck.ltCheckForbiddenSelf(&x.Sig, "E0401", "can't use `Self` from outer item")
			if x.Body != nil {
				if outerGeneric {
					ck.ltCheckForbiddenSelf(x.Body, "E0401", "can't use `Self` from outer item")
				} else {
					ck.ltCheckForbiddenSelfTypesOnly(x.Body, "E0401", "can't use `Self` from outer item")
				}
			}
			return false
		case *syntax.ConstItem:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			ck.ltCheckForbiddenSelf(x.Type, "E0401", "can't use `Self` from outer item")
			if x.Value != nil {
				if outerGeneric {
					ck.ltCheckForbiddenSelf(x.Value, "E0401", "can't use `Self` from outer item")
				} else {
					ck.ltCheckForbiddenSelfTypesOnly(x.Value, "E0401", "can't use `Self` from outer item")
				}
			}
			return false
		}
		return true
	})
}

func (ck *checker) ltCheckForbiddenSelfTypesOnly(node any, code, msg string) {
	visitSyntax(node, func(n any) bool {
		switch x := n.(type) {
		case *syntax.StructItem, *syntax.EnumItem, *syntax.ImplItem, *syntax.TraitItem:
			return false
		case *syntax.PathType:
			if x.Path != nil && x.Path.QSelf == nil && !x.Path.Global && len(x.Path.Segments) == 1 && x.Path.Segments[0].Name == "Self" {
				ck.errorf(x.Path.Pos, code, "%s", msg)
				return false
			}
		}
		return true
	})
}

func ltPathHasTypeArg(p *syntax.Path) bool {
	if p == nil {
		return false
	}
	for _, seg := range p.Segments {
		if seg.Args != nil {
			for _, ga := range seg.Args.Args {
				if ga.Type != nil {
					return true
				}
			}
		}
	}
	return false
}

func (ck *checker) ltCheckUseCaptureBounds(ret syntax.Type, selfCtx string, tyConst, lts, fnParams map[string]bool, sc *ltModScope) {
	visitSyntax(ret, func(n any) bool {
		it, ok := n.(*syntax.ImplTraitType)
		if !ok {
			return true
		}
		for _, b := range it.Bounds {
			if b.Lifetime != "use" {
				continue
			}
			for _, arg := range b.UseArgs {
				if arg == "'_" || arg == "'static" {
					continue
				}
				if strings.HasPrefix(arg, "'") {
					continue
				}
				if arg == "Self" {
					if selfCtx == "" {
						ck.errorf(b.LtPos, "E0411", "cannot find type or const parameter `Self` in this scope")
					} else if selfCtx == "impl" {
						ck.errorf(b.LtPos, "E0799", "`Self` can't be captured in `use<...>` precise captures list, since it is an alias")
					}
					continue
				}
				if tyConst[arg] {
					continue
				}
				if fnParams[arg] || sc.fns[arg] || sc.structs[arg] != nil || sc.enums[arg] != nil || sc.traits[arg] != nil || sc.consts[arg] || sc.mods[arg] != nil {
					ck.errorf(b.LtPos, "E0799", "expected type or const parameter, found `%s`", arg)
				} else {
					ck.errorf(b.LtPos, "E0800", "cannot find type or const parameter `%s` in this scope", arg)
				}
			}
		}
		return true
	})
}

func (ck *checker) ltCheckFnAmbigAssoc(fn *syntax.FnItem, traitAssocTys map[string]map[string]bool) {
	boundsByParam := map[string][]string{}
	for _, gp := range fn.Sig.Generics.Params {
		if gp.Kind == syntax.TypeParam {
			for _, b := range gp.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					boundsByParam[gp.Name] = append(boundsByParam[gp.Name], b.Trait.Segments[len(b.Trait.Segments)-1].Name)
				}
			}
		}
	}
	for _, wp := range fn.Sig.Generics.Where {
		if pn := ltSimpleTypeName(wp.Type); pn != "" {
			for _, b := range wp.Bounds {
				if b.Trait != nil && len(b.Trait.Segments) > 0 {
					boundsByParam[pn] = append(boundsByParam[pn], b.Trait.Segments[len(b.Trait.Segments)-1].Name)
				}
			}
		}
	}
	// Find params with >= 2 traits defining the same associated type.
	ambig := map[string]map[string]bool{}
	for pn, trs := range boundsByParam {
		if len(trs) < 2 {
			continue
		}
		counts := map[string]int{}
		seenTr := map[string]bool{}
		for _, tr := range trs {
			if seenTr[tr] {
				continue
			}
			seenTr[tr] = true
			for aName := range traitAssocTys[tr] {
				counts[aName]++
				if counts[aName] >= 2 {
					if ambig[pn] == nil {
						ambig[pn] = map[string]bool{}
					}
					ambig[pn][aName] = true
				}
			}
		}
	}
	if len(ambig) == 0 {
		return
	}
	visitSyntax(fn, func(n any) bool {
		if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 2 {
			if m := ambig[pt.Path.Segments[0].Name]; m != nil && m[pt.Path.Segments[1].Name] {
				ck.errorf(pt.Path.Pos, "E0221", "ambiguous associated type `%s` in bounds of `%s`", pt.Path.Segments[1].Name, pt.Path.Segments[0].Name)
			}
		}
		return true
	})
}

// ---------------------------------------------------------------------------
// 12. Unions (E0740), Packed field refs (E0793), Const mut/addr_of (E0764, E0745),
//     Late-bound lifetimes (E0794), Prim generic args (E0107), Transmute (E0512),
//     Unsized move/call (E0161, E0033), Recursion limit deref (E0055)
// ---------------------------------------------------------------------------

func (ck *checker) ltCheckUnionsPackedConstAndMisc(f *syntax.File) {
	// Index structs, enums, aliases, Copy/Drop impls, traits, and local fns.
	structs := map[string]*syntax.StructItem{}
	enums := map[string]*syntax.EnumItem{}
	aliases := map[string]syntax.Type{}
	hasCopy := map[string]bool{}
	hasDrop := map[string]bool{}
	packedStructs := map[string]*syntax.StructItem{}
	localFns := map[string]*syntax.FnItem{}
	// Trait methods: traitName -> methodName -> FnItem
	traitMethods := map[string]map[string]*syntax.FnItem{}

	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.StructItem:
			if _, ok := structs[x.Name]; !ok {
				structs[x.Name] = x
			}
			if ltDerivesTrait(x.Attrs, "Copy") {
				hasCopy[x.Name] = true
			}
			if ltParseReprs(x.Attrs).hasPacked {
				packedStructs[x.Name] = x
			}
		case *syntax.EnumItem:
			if _, ok := enums[x.Name]; !ok {
				enums[x.Name] = x
			}
			if ltDerivesTrait(x.Attrs, "Copy") {
				hasCopy[x.Name] = true
			}
		case *syntax.TypeAliasItem:
			if x.Type != nil {
				if _, ok := aliases[x.Name]; !ok {
					aliases[x.Name] = x.Type
				}
			}
		case *syntax.ImplItem:
			if x.Trait != nil && !x.Negative && len(x.Trait.Segments) > 0 {
				tr := x.Trait.Segments[len(x.Trait.Segments)-1].Name
				sn := ltSimpleTypeName(x.SelfTy)
				if sn != "" {
					if tr == "Copy" {
						hasCopy[sn] = true
					} else if tr == "Drop" {
						hasDrop[sn] = true
					}
				}
			}
		case *syntax.TraitItem:
			m := map[string]*syntax.FnItem{}
			for _, sub := range x.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
					m[fn.Name] = fn
				}
			}
			traitMethods[x.Name] = m
		case *syntax.FnItem:
			if _, ok := localFns[x.Name]; !ok {
				localFns[x.Name] = x
			}
		}
		return true
	})

	// E0740: union fields must be Copy or ManuallyDrop (or refs / raw ptrs / primitives).
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		st, ok := n.(*syntax.StructItem)
		if !ok || !st.Union {
			return true
		}
		copyParams := map[string]bool{}
		allTyParams := map[string]bool{}
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				allTyParams[gp.Name] = true
				for _, b := range gp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
						// Any non-Sized trait bound may have Copy as a supertrait!
						if tn != "Sized" {
							copyParams[gp.Name] = true
						}
					}
				}
			}
		}
		for _, wp := range st.Generics.Where {
			if pn := ltSimpleTypeName(wp.Type); pn != "" {
				for _, b := range wp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
						if tn != "Sized" {
							copyParams[pn] = true
						}
					}
				}
			}
		}
		for _, fld := range st.Fields {
			if !ck.in.cfgAttrs(fld.Attrs) {
				continue
			}
			if ltUnionFieldForbidden(fld.Type, allTyParams, copyParams, structs, enums, aliases, hasCopy, hasDrop, 0) {
				pos := fld.Pos
				if pos.Line == 0 {
					pos = fld.Start
				}
				ck.errorf(pos, "E0740", "field must implement `Copy` or be wrapped in `ManuallyDrop<...>` to be used in a union")
				break
			}
		}
		return true
	})

	// E0764 & E0745: const / static mutable temporary borrow and addr_of!(temporary).
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.ConstItem:
			if x.Value != nil {
				ck.ltCheckConstInit(x.Value)
			}
		case *syntax.StaticItem:
			if !x.Mut && x.Value != nil {
				ck.ltCheckConstInit(x.Value)
			}
		}
		return true
	})

	// E0793 (packed field ref), E0794 (late-bound turbofish), E0107 (prim method generics),
	// E0512 (transmute size), E0161 (unsized dyn call / return), E0033 (deref &dyn), E0055 (recursion limit).
	recLimit := 0
	for _, a := range f.Attrs {
		if a.Inner && a.Path == "recursion_limit" {
			if n := limitValue(a); n > 0 {
				recLimit = n
			}
		}
	}

	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		fn, ok := n.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		ck.ltCheckFnBodyMisc(fn, structs, aliases, packedStructs, localFns, traitMethods, recLimit)
		return true
	})
}

func ltUnionFieldForbidden(t syntax.Type, allTyParams, copyParams map[string]bool, structs map[string]*syntax.StructItem, enums map[string]*syntax.EnumItem, aliases map[string]syntax.Type, hasCopy, hasDrop map[string]bool, depth int) bool {
	if t == nil || depth > 10 {
		return false
	}
	switch x := unparenType(t).(type) {
	case *syntax.RefType, *syntax.PtrType, *syntax.FnPtrType, *syntax.NeverType:
		return false // &T, &mut T, *const T, *mut T, fn(), ! are all allowed in unions!
	case *syntax.TupleType:
		for _, el := range x.Elems {
			if ltUnionFieldForbidden(el, allTyParams, copyParams, structs, enums, aliases, hasCopy, hasDrop, depth+1) {
				return true
			}
		}
		return false
	case *syntax.ArrayType:
		return ltUnionFieldForbidden(x.Elem, allTyParams, copyParams, structs, enums, aliases, hasCopy, hasDrop, depth+1)
	case *syntax.PathType:
		if x.Path == nil || x.Path.QSelf != nil || len(x.Path.Segments) == 0 {
			return false
		}
		name := x.Path.Segments[len(x.Path.Segments)-1].Name
		if name == "ManuallyDrop" || name == "PhantomData" || ltBuiltinTypes[name] {
			return false
		}
		switch name {
		case "String", "Vec", "Box", "Rc", "Arc", "BTreeMap", "HashMap", "File", "Mutex":
			return true
		}
		if len(x.Path.Segments) == 1 {
			if allTyParams[name] {
				return !copyParams[name]
			}
			if target, ok := aliases[name]; ok {
				return ltUnionFieldForbidden(target, allTyParams, copyParams, structs, enums, aliases, hasCopy, hasDrop, depth+1)
			}
			if hasDrop[name] {
				return true
			}
			if hasCopy[name] {
				return false
			}
			if st, ok := structs[name]; ok && !st.Union && len(st.Generics.Params) == 0 {
				// Non-Copy local struct: forbidden if it contains any non-Copy field or doesn't derive/impl Copy.
				for _, fld := range st.Fields {
					if ltUnionFieldForbidden(fld.Type, nil, nil, structs, enums, aliases, hasCopy, hasDrop, depth+1) {
						return true
					}
				}
				return true
			}
		}
	}
	return false
}

func (ck *checker) ltCheckConstInit(e syntax.Expr) {
	if e == nil {
		return
	}
	// E0764: top-level `&mut "..."` or `&mut [...]` (mutable borrow of temporary in const/static).
	if re, ok := e.(*syntax.RefExpr); ok && re.Mut && !re.Raw {
		switch x := re.X.(type) {
		case *syntax.LitExpr:
			ck.errorf(re.Pos, "E0764", "mutable borrows of temporaries that have their lifetime extended until the end of the program are not allowed")
		case *syntax.ArrayExpr, *syntax.ArrayRepeatExpr:
			ck.errorf(re.Pos, "E0764", "mutable borrows of temporaries that have their lifetime extended until the end of the program are not allowed")
		case *syntax.UnaryExpr:
			if x.Op == "-" {
				ck.errorf(re.Pos, "E0764", "mutable borrows of temporaries that have their lifetime extended until the end of the program are not allowed")
			}
		}
	}
	// E0745: `addr_of!(temporary)` inside const initializer.
	visitSyntax(e, func(n any) bool {
		mc, ok := n.(*syntax.MacroCall)
		if !ok || mc.Path == nil || len(mc.Path.Segments) == 0 {
			return true
		}
		last := mc.Path.Segments[len(mc.Path.Segments)-1].Name
		if last != "addr_of" && last != "addr_of_mut" {
			return true
		}
		// Check if the macro tokens look like a temporary (function call `f(...)`, literal, array).
		toks := mc.Tokens
		if len(toks) > 0 {
			hasParenCall := false
			for i := 1; i < len(toks); i++ {
				if toks[i].Is("(") && toks[i-1].Kind == syntax.Ident {
					hasParenCall = true
					break
				}
			}
			if hasParenCall || isLit(toks[0]) {
				ck.errorf(mc.Pos, "E0745", "cannot take address of a temporary")
			}
		}
		return true
	})
}

var ltZeroGenericPrimMethods = map[string]bool{
	"checked_add": true, "checked_sub": true, "checked_mul": true, "checked_div": true,
	"wrapping_add": true, "wrapping_sub": true, "wrapping_mul": true,
	"saturating_add": true, "saturating_sub": true, "saturating_mul": true,
	"overflowing_add": true, "overflowing_sub": true, "overflowing_mul": true,
	"count_ones": true, "count_zeros": true, "leading_zeros": true, "trailing_zeros": true,
	"abs": true, "pow": true, "min": true, "max": true,
}

func (ck *checker) ltCheckFnBodyMisc(fn *syntax.FnItem, structs map[string]*syntax.StructItem, aliases map[string]syntax.Type, packedStructs map[string]*syntax.StructItem, localFns map[string]*syntax.FnItem, traitMethods map[string]map[string]*syntax.FnItem, recLimit int) {
	// Track local variable types within this function body.
	varTypes := map[string]syntax.Type{}
	varRefDepth := map[string]int{} // for E0055: number of leading `&` on a local binding
	for _, p := range fn.Sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name != "_" && p.Type != nil {
			varTypes[ip.Name] = p.Type
		}
	}
	// Also collect nested structs inside the function body (like `#[repr(packed)] struct Foo`).
	localPacked := map[string]*syntax.StructItem{}
	for k, v := range packedStructs {
		localPacked[k] = v
	}
	localStructs := map[string]*syntax.StructItem{}
	for k, v := range structs {
		localStructs[k] = v
	}
	visitSyntax(fn.Body, func(n any) bool {
		if st, ok := n.(*syntax.StructItem); ok && ck.in.cfgAttrs(st.Attrs) {
			localStructs[st.Name] = st
			if ltParseReprs(st.Attrs).hasPacked {
				localPacked[st.Name] = st
			}
		}
		return true
	})

	// Helper: check if `varName.fieldName` is a field of a packed struct with align > 1.
	isPackedUnalignedField := func(varName, fieldName string) bool {
		vt := varTypes[varName]
		if vt == nil {
			return false
		}
		sn := ltSimpleTypeName(vt)
		st := localPacked[sn]
		if st == nil {
			return false
		}
		for _, fld := range st.Fields {
			if fld.Name == fieldName && ck.in.cfgAttrs(fld.Attrs) {
				return ltDefinitelyAlignGt1(fld.Type, localStructs, aliases, 0) || ltIsStringOrVecOrBox(fld.Type)
			}
		}
		return false
	}

	// Collect param/let types and check expressions.
	visitSyntax(fn.Body, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.LetStmt:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			// E0033: `let &x = trait_obj;` where trait_obj is `&dyn Trait`.
			if rp, ok := x.Pat.(*syntax.RefPat); ok && rp != nil {
				if _, isNestedRef := rp.Elem.(*syntax.RefPat); !isNestedRef {
					if pe, ok := x.Init.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
						if vt := varTypes[pe.Path.Segments[0].Name]; vt != nil {
							if rt, ok := unparenType(vt).(*syntax.RefType); ok {
								if _, isDyn := unparenType(rt.Elem).(*syntax.DynTraitType); isDyn {
									ck.errorf(rp.Pos, "E0033", "type `&dyn ...` cannot be dereferenced")
								}
							}
						}
					}
				}
			}
			// Record variable type from annotation or struct literal / ref expr.
			if ip, ok := x.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
				if x.Type != nil {
					varTypes[ip.Name] = x.Type
				} else if se, ok := x.Init.(*syntax.StructExpr); ok && se.Path != nil && len(se.Path.Segments) == 1 {
					varTypes[ip.Name] = &syntax.PathType{Path: se.Path}
				}
				if d := ltCountLeadingRefs(x.Init); d > 0 {
					varRefDepth[ip.Name] = d
				}
			}
			// E0512: `let target: DstTy = transmute(src);`
			if x.Type != nil && x.Init != nil {
				ck.ltCheckTransmuteWithTarget(x.Init, x.Type, varTypes, localStructs, aliases, &fn.Sig.Generics)
			}
		case *syntax.RefExpr:
			// E0793: `&packed.field` or `&packed.arr[i]` (NOT `&*packed.field` and NOT `&raw`).
			if !x.Raw {
				var baseVar, fieldName string
				switch inner := x.X.(type) {
				case *syntax.FieldExpr:
					if pe, ok := inner.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
						baseVar = pe.Path.Segments[0].Name
						fieldName = inner.Name
					}
				case *syntax.IndexExpr:
					if fe, ok := inner.X.(*syntax.FieldExpr); ok {
						if pe, ok := fe.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
							baseVar = pe.Path.Segments[0].Name
							fieldName = fe.Name
						}
					}
				}
				if baseVar != "" && isPackedUnalignedField(baseVar, fieldName) {
					ck.errorf(x.Pos, "E0793", "reference to packed field is unaligned")
				}
			}
		case *syntax.MacroCall:
			// E0793: `println!("{}", foo.x)` where `foo` is #[repr(packed)] and `x` has align > 1.
			if len(localPacked) > 0 && x.Path != nil && len(x.Path.Segments) > 0 {
				mName := x.Path.Segments[len(x.Path.Segments)-1].Name
				switch mName {
				case "println", "print", "eprintln", "eprint", "format", "write", "writeln", "dbg", "assert_eq", "assert_ne":
					for i := 0; i+2 < len(x.Tokens); i++ {
						if x.Tokens[i].Kind == syntax.Ident && x.Tokens[i+1].Is(".") && x.Tokens[i+2].Kind == syntax.Ident {
							if isPackedUnalignedField(x.Tokens[i].Text, x.Tokens[i+2].Text) {
								ck.errorf(x.Tokens[i].Pos, "E0793", "reference to packed field is unaligned")
							}
						}
					}
				}
			}
		case *syntax.PathExpr:
			// E0794: `foo::<'static>` where `foo` has late-bound lifetime parameter.
			if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 1 {
				seg := x.Path.Segments[0]
				if seg.Args != nil && ltHasLifetimeArg(seg.Args) {
					if targetFn, ok := localFns[seg.Name]; ok && ltHasLateBoundLifetime(targetFn) {
						ck.errorf(seg.Pos, "E0794", "cannot specify lifetime arguments explicitly if late bound lifetime parameters are present")
					}
				}
			}
			// E0107: `i8::checked_sub::<true>` (primitive inherent method with generic args).
			if x.Path != nil && x.Path.QSelf == nil && len(x.Path.Segments) == 2 {
				if ltBuiltinTypes[x.Path.Segments[0].Name] {
					seg1 := x.Path.Segments[1]
					if seg1.Args != nil && len(seg1.Args.Args) > 0 && ltZeroGenericPrimMethods[seg1.Name] {
						ck.errorf(seg1.Pos, "E0107", "method takes 0 generic arguments but %d generic arguments were supplied", len(seg1.Args.Args))
					}
				}
			}
		case *syntax.CallExpr:
			// E0512: `takes_u8(std::mem::transmute(0u16))`
			if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				if callee, ok := localFns[pe.Path.Segments[0].Name]; ok {
					for i, arg := range x.Args {
						if i < len(callee.Sig.Params) && callee.Sig.Params[i].Type != nil {
							ck.ltCheckTransmuteWithTarget(arg, callee.Sig.Params[i].Type, varTypes, localStructs, aliases, &fn.Sig.Generics)
						}
					}
				}
			}
		case *syntax.MethodCallExpr:
			// E0055: deref recursion limit exceeded on method call (`&&&&&Foo`).
			if recLimit > 0 {
				if pe, ok := x.Recv.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if d := varRefDepth[pe.Path.Segments[0].Name]; d > recLimit {
						ck.errorf(x.Pos, "E0055", "reached the recursion limit while auto-dereferencing")
					}
				}
			}
			// E0161: calling a `self`-by-value method on `Box<dyn Trait>` or returning unsized `[T]` from `&dyn Trait`.
			if pe, ok := x.Recv.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				if vt := varTypes[pe.Path.Segments[0].Name]; vt != nil {
					if dynTr := ltDynTraitName(vt); dynTr != "" {
						if m := traitMethods[dynTr]; m != nil {
							if mfn := m[x.Method]; mfn != nil {
								// Case 1: `fn f(self)` called on `Box<dyn Trait>`.
								if ltIsBoxDyn(vt) && mfn.Sig.SelfParam != nil && !mfn.Sig.SelfParam.Ref && mfn.Sig.SelfParam.Type == nil {
									ck.errorf(x.Pos, "E0161", "cannot move a value of type `dyn %s`: the size of `dyn %s` cannot be statically determined", dynTr, dynTr)
								}
								// Case 2: method returns unsized `[T]` or `str`.
								if mfn.Sig.Ret != nil {
									if _, isSlice := unparenType(mfn.Sig.Ret).(*syntax.SliceType); isSlice {
										ck.errorf(x.Pos, "E0161", "cannot move a value of unsized type")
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
}

func ltIsStringOrVecOrBox(t syntax.Type) bool {
	if pt, ok := unparenType(t).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
		switch pt.Path.Segments[len(pt.Path.Segments)-1].Name {
		case "String", "Vec", "Box", "Rc", "Arc":
			return true
		}
	}
	return false
}

func ltCountLeadingRefs(e syntax.Expr) int {
	n := 0
	for {
		re, ok := e.(*syntax.RefExpr)
		if !ok {
			return n
		}
		n++
		e = re.X
	}
}

func ltHasLifetimeArg(ga *syntax.GenericArgs) bool {
	for _, a := range ga.Args {
		if a.Lifetime != "" {
			return true
		}
	}
	return false
}

func ltHasLateBoundLifetime(fn *syntax.FnItem) bool {
	// Collect lifetimes that appear in where-clauses or have bounds (early-bound).
	early := map[string]bool{}
	var lts []string
	for _, gp := range fn.Sig.Generics.Params {
		if gp.Kind == syntax.LifetimeParam {
			lts = append(lts, gp.Name)
			if len(gp.Bounds) > 0 {
				early[gp.Name] = true
			}
		}
	}
	if len(lts) == 0 {
		return false
	}
	for _, wp := range fn.Sig.Generics.Where {
		if wp.Lifetime != "" {
			early[wp.Lifetime] = true
		}
		for _, b := range wp.Bounds {
			if b.Lifetime != "" {
				early[b.Lifetime] = true
			}
		}
	}
	for _, p := range fn.Sig.Params {
		if _, isAPIT := unparenType(p.Type).(*syntax.ImplTraitType); isAPIT {
			// Lifetimes mentioned inside an `impl Trait` parameter (APIT) are
			// early-bound (the APIT desugars to a bounded generic type parameter).
			for _, lt := range lts {
				if ltTypeMentionsLifetime(p.Type, lt) {
					early[lt] = true
				}
			}
		}
	}
	for _, lt := range lts {
		if early[lt] {
			continue
		}
		// Appears in param types -> late-bound!
		for _, p := range fn.Sig.Params {
			if ltTypeMentionsLifetime(p.Type, lt) {
				return true
			}
		}
	}
	return false
}

func ltDynTraitName(t syntax.Type) string {
	t = unparenType(t)
	if rt, ok := t.(*syntax.RefType); ok {
		t = unparenType(rt.Elem)
	}
	if pt, ok := t.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
		seg := pt.Path.Segments[len(pt.Path.Segments)-1]
		if (seg.Name == "Box" || seg.Name == "Option") && seg.Args != nil && len(seg.Args.Args) > 0 && seg.Args.Args[0].Type != nil {
			return ltDynTraitName(seg.Args.Args[0].Type)
		}
	}
	if dt, ok := t.(*syntax.DynTraitType); ok {
		for _, b := range dt.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				return b.Trait.Segments[len(b.Trait.Segments)-1].Name
			}
		}
	}
	return ""
}

func ltIsBoxDyn(t syntax.Type) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	seg := pt.Path.Segments[len(pt.Path.Segments)-1]
	if seg.Name == "Box" && seg.Args != nil && len(seg.Args.Args) > 0 && seg.Args.Args[0].Type != nil {
		_, isDyn := unparenType(seg.Args.Args[0].Type).(*syntax.DynTraitType)
		return isDyn
	}
	return false
}

func (ck *checker) ltCheckTransmuteWithTarget(e syntax.Expr, dstTy syntax.Type, varTypes map[string]syntax.Type, structs map[string]*syntax.StructItem, aliases map[string]syntax.Type, fnGen *syntax.Generics) {
	// Unwrap unsafe block: `unsafe { transmute(x) }`.
	if blk, ok := e.(*syntax.BlockExpr); ok && len(blk.Stmts) == 1 {
		if es, ok := blk.Stmts[0].(*syntax.ExprStmt); ok && !es.Semi {
			e = es.Expr
		}
	}
	ce, ok := e.(*syntax.CallExpr)
	if !ok || len(ce.Args) != 1 {
		return
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) == 0 {
		return
	}
	if pe.Path.Segments[len(pe.Path.Segments)-1].Name != "transmute" {
		return
	}
	// Determine source type from explicit turbofish, literal suffix, struct expr, or local var type.
	var srcTy syntax.Type
	lastSeg := pe.Path.Segments[len(pe.Path.Segments)-1]
	if lastSeg.Args != nil && len(lastSeg.Args.Args) >= 2 && lastSeg.Args.Args[0].Type != nil && lastSeg.Args.Args[1].Type != nil {
		srcTy = lastSeg.Args.Args[0].Type
		dstTy = lastSeg.Args.Args[1].Type
	} else {
		arg := ce.Args[0]
		switch a := arg.(type) {
		case *syntax.LitExpr:
			if a.Suffix != "" {
				srcTy = &syntax.PathType{Path: &syntax.Path{Segments: []syntax.PathSegment{{Name: a.Suffix}}}}
			}
		case *syntax.PathExpr:
			if a.Path != nil && len(a.Path.Segments) == 1 {
				srcTy = varTypes[a.Path.Segments[0].Name]
			}
		}
	}
	if srcTy == nil || dstTy == nil {
		return
	}
	// Case 1: both have known concrete byte sizes and they differ!
	sSize, sAlign, sOK := ltKnownSizeAlign(srcTy, structs, aliases, 0)
	dSize, dAlign, dOK := ltKnownSizeAlign(dstTy, structs, aliases, 0)
	_ = sAlign
	_ = dAlign
	if sOK && dOK && sSize != dSize {
		ck.errorf(ce.Pos, "E0512", "cannot transmute between types of different sizes, or dependently-sized types")
		return
	}
	// Case 2: transmute between two distinct associated types on generic param `T` (`T::A` -> `T::B`).
	if ltIsGenericAssocProj(srcTy, fnGen) && ltIsGenericAssocProj(dstTy, fnGen) && ltAssocProjKey(srcTy) != ltAssocProjKey(dstTy) {
		ck.errorf(ce.Pos, "E0512", "cannot transmute between types of different sizes, or dependently-sized types")
		return
	}
	// Case 3: transmute between a `#[repr(packed)]` struct and a non-packed struct with concrete padded fields.
	if sPt, ok := unparenType(srcTy).(*syntax.PathType); ok && sPt.Path != nil && len(sPt.Path.Segments) == 1 {
		if dPt, ok := unparenType(dstTy).(*syntax.PathType); ok && dPt.Path != nil && len(dPt.Path.Segments) == 1 {
			sSt := structs[sPt.Path.Segments[0].Name]
			dSt := structs[dPt.Path.Segments[0].Name]
			if sSt != nil && dSt != nil && ltParseReprs(sSt.Attrs).hasPacked != ltParseReprs(dSt.Attrs).hasPacked {
				// Substitute dPt's generic args into both structs if same arity and compare sizes!
				dS, _, dOK2 := ltStructInstSizeAlign(dSt, dPt.Path.Segments[0].Args, structs, aliases, 0)
				sS, _, sOK2 := ltStructInstSizeAlign(sSt, dPt.Path.Segments[0].Args, structs, aliases, 0)
				if dOK2 && sOK2 && dS != sS {
					ck.errorf(ce.Pos, "E0512", "cannot transmute between types of different sizes, or dependently-sized types")
				}
			}
		}
	}
}

func ltIsGenericAssocProj(t syntax.Type, gen *syntax.Generics) bool {
	if gen == nil {
		return false
	}
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || pt.Path.QSelf != nil || len(pt.Path.Segments) != 2 {
		return false
	}
	head := pt.Path.Segments[0].Name
	for _, gp := range gen.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == head {
			return true
		}
	}
	return false
}

func ltAssocProjKey(t syntax.Type) string {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) != 2 {
		return ""
	}
	return pt.Path.Segments[0].Name + "::" + pt.Path.Segments[1].Name
}

func ltKnownSizeAlign(t syntax.Type, structs map[string]*syntax.StructItem, aliases map[string]syntax.Type, depth int) (size, align int, ok bool) {
	if t == nil || depth > 8 {
		return 0, 0, false
	}
	switch x := unparenType(t).(type) {
	case *syntax.TupleType:
		if len(x.Elems) == 0 {
			return 0, 1, true
		}
		return 0, 0, false
	case *syntax.ArrayType:
		n, nok := ltEvalSimpleUint(x.Len)
		if !nok {
			return 0, 0, false
		}
		es, ea, eok := ltKnownSizeAlign(x.Elem, structs, aliases, depth+1)
		if !eok {
			return 0, 0, false
		}
		return int(n) * es, ea, true
	case *syntax.PathType:
		if x.Path == nil || x.Path.QSelf != nil || len(x.Path.Segments) != 1 {
			return 0, 0, false
		}
		seg := x.Path.Segments[0]
		switch seg.Name {
		case "bool", "u8", "i8":
			return 1, 1, true
		case "u16", "i16":
			return 2, 2, true
		case "u32", "i32", "f32", "char":
			return 4, 4, true
		case "u64", "i64", "f64", "usize", "isize":
			return 8, 8, true
		case "u128", "i128":
			return 16, 16, true
		}
		if target, ok := aliases[seg.Name]; ok {
			return ltKnownSizeAlign(target, structs, aliases, depth+1)
		}
		if st, ok := structs[seg.Name]; ok && !st.Union {
			return ltStructInstSizeAlign(st, seg.Args, structs, aliases, depth+1)
		}
	}
	return 0, 0, false
}

func ltStructInstSizeAlign(st *syntax.StructItem, args *syntax.GenericArgs, structs map[string]*syntax.StructItem, aliases map[string]syntax.Type, depth int) (int, int, bool) {
	if depth > 8 {
		return 0, 0, false
	}
	subst := map[string]syntax.Type{}
	if len(st.Generics.Params) > 0 {
		if args == nil {
			return 0, 0, false
		}
		ai := 0
		for _, gp := range st.Generics.Params {
			if gp.Kind == syntax.TypeParam {
				for ai < len(args.Args) && args.Args[ai].Type == nil {
					ai++
				}
				if ai >= len(args.Args) {
					return 0, 0, false
				}
				subst[gp.Name] = args.Args[ai].Type
				ai++
			}
		}
	}
	packed := ltParseReprs(st.Attrs).hasPacked
	total := 0
	maxAlign := 1
	for _, fld := range st.Fields {
		ft := fld.Type
		if pt, ok := unparenType(ft).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
			if sub, ok := subst[pt.Path.Segments[0].Name]; ok {
				ft = sub
			}
		}
		fs, fa, fok := ltKnownSizeAlign(ft, structs, aliases, depth+1)
		if !fok {
			return 0, 0, false
		}
		if packed {
			total += fs
		} else {
			if fa > maxAlign {
				maxAlign = fa
			}
			if rem := total % fa; rem != 0 {
				total += fa - rem
			}
			total += fs
		}
	}
	if !packed && maxAlign > 1 {
		if rem := total % maxAlign; rem != 0 {
			total += maxAlign - rem
		}
	}
	return total, maxAlign, true
}

// ---------------------------------------------------------------------------
// 13. Lex-assisted checks: E0539 (cfg_attr), E0783 (`...` range in 2021+),
//     E0615 (`.method::<T>` missing parentheses)
// ---------------------------------------------------------------------------

func (ck *checker) ltCheckLexExtra(f *syntax.File) {
	if ck.in.g.src == "" {
		return
	}
	toks, err := syntax.Lex(ck.in.g.file, ck.in.g.src, ck.in.g.edition)
	if err != nil {
		return
	}
	// Collect line ranges of macro_rules! definitions so we never fire on macro bodies.
	inMacroDef := make([]bool, len(toks))
	for i := 0; i+3 < len(toks); i++ {
		if toks[i].Is("macro_rules") && toks[i+1].Is("!") {
			// Skip name and delimited body.
			j := i + 3
			if j < len(toks) && (toks[j].Is("{") || toks[j].Is("(") || toks[j].Is("[")) {
				end := groupEnd(toks, j)
				if end > j {
					for k := i; k <= end && k < len(toks); k++ {
						inMacroDef[k] = true
					}
					i = end
				}
			}
		}
	}

	// Collect lines of active RangePats for E0783 so we never fire on cfg-stripped code.
	rangePatLines := map[int32]bool{}
	if ck.in.g.edition >= syntax.Edition2021 {
		visitSyntax(f, func(n any) bool {
			if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
				return false
			}
			if rp, ok := n.(*syntax.RangePat); ok && rp.Inclusive && rp.Lo != nil && rp.Hi != nil {
				rangePatLines[rp.Lo.ExprPos().Line] = true
			}
			return true
		})
	}

	for i := 0; i < len(toks); i++ {
		if inMacroDef[i] {
			continue
		}
		// E0539: #[cfg_attr(pred)] or #![cfg_attr(a())] (missing attr or invalid predicate call).
		if toks[i].Is("#") && i+4 < len(toks) {
			j := i + 1
			if toks[j].Is("!") {
				j++
			}
			if j+3 < len(toks) && toks[j].Is("[") && toks[j+1].Is("cfg_attr") && toks[j+2].Is("(") {
				end := groupEnd(toks, j+2)
				if end > j+2 {
					inner := toks[j+3 : end]
					parts := splitTopCommas(inner)
					hasComma := false
					depth := 0
					for _, t := range inner {
						switch t.Text {
						case "(", "[", "{":
							depth++
						case ")", "]", "}":
							if depth > 0 {
								depth--
							}
						case ",":
							if depth == 0 {
								hasComma = true
							}
						}
					}
					if len(parts) == 1 && !hasComma && len(parts[0]) > 0 {
						ck.errorf(toks[j+1].Pos, "E0539", "malformed `cfg_attr` attribute input")
					} else if len(parts) >= 1 && len(parts[0]) >= 3 && parts[0][0].Kind == syntax.Ident && parts[0][1].Is("(") {
						switch parts[0][0].Text {
						case "all", "any", "not":
						default:
							ck.errorf(parts[0][0].Pos, "E0539", "malformed `cfg_attr` attribute input")
						}
					}
				}
			}
		}

		// E0783: `...` inclusive range patterns in edition 2021+.
		if ck.in.g.edition >= syntax.Edition2021 && toks[i].Is("...") && rangePatLines[toks[i].Pos.Line] {
			if i > 0 && i+1 < len(toks) {
				prev := toks[i-1]
				next := toks[i+1]
				if (prev.Kind == syntax.Int || prev.Kind == syntax.Char) &&
					(next.Kind == syntax.Int || next.Kind == syntax.Char || next.Is("-")) {
					ck.errorf(toks[i].Pos, "E0783", "`...` range patterns are deprecated")
				}
			}
		}

		// E0615: `.method::<...>` without trailing `(`.
		if toks[i].Is(".") && i+4 < len(toks) && toks[i+1].Kind == syntax.Ident && toks[i+2].Is("::") && toks[i+3].Is("<") {
			// Find matching `>`.
			depth := 0
			end := -1
			for k := i + 3; k < len(toks); k++ {
				if toks[k].Is("<") {
					depth++
				} else if toks[k].Is(">") {
					depth--
					if depth == 0 {
						end = k
						break
					}
				} else if toks[k].Is(">>") {
					depth -= 2
					if depth <= 0 {
						end = k
						break
					}
				} else if toks[k].Is(";") || toks[k].Is("{") || toks[k].Is("}") {
					break
				}
			}
			if end > 0 && (end+1 >= len(toks) || !toks[end+1].Is("(")) {
				ck.errorf(toks[i+1].Pos, "E0615", "attempted to take value of method `%s`", toks[i+1].Text)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 14. Duplicates, Imports & Path Resolution:
//     E0254, E0255, E0260, E0405, E0428, E0432, E0433
// ---------------------------------------------------------------------------

var ltStdTimeExports = map[string]bool{
	"Duration":              true,
	"Instant":               true,
	"SystemTime":            true,
	"SystemTimeError":       true,
	"TryFromFloatSecsError": true,
	"UNIX_EPOCH":            true,
}

var ltKnownStdTypes = map[string]bool{
	"Iter": true, "IterMut": true, "Vec": true, "String": true, "Box": true,
	"Option": true, "Result": true, "HashMap": true, "HashSet": true,
	"BTreeMap": true, "BTreeSet": true, "Rc": true, "Arc": true,
	"Cell": true, "RefCell": true, "Mutex": true, "RwLock": true,
	"Duration": true, "Instant": true, "Path": true, "PathBuf": true,
	"File": true, "PhantomData": true, "Pin": true, "ManuallyDrop": true,
	"Cow": true, "Error": true, "Formatter": true, "Debug": true, "Display": true,
}

func (ck *checker) ltCheckDuplicatesAndImports(f *syntax.File) {
	// 1. E0428: duplicate #[macro_export] macro_rules! across the entire crate (including expandedItems).
	exportedMacros := map[string]syntax.Pos{}
	checkMacroExport := func(m *syntax.MacroRulesItem) {
		if !ck.in.cfgAttrs(m.Attrs) || !hasAttr(m.Attrs, "macro_export") {
			return
		}
		if _, dup := exportedMacros[m.Name]; dup {
			ck.errorf(m.Pos, "E0428", "the name `%s` is defined multiple times", m.Name)
		} else {
			exportedMacros[m.Name] = m.Pos
		}
	}
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		if m, ok := n.(*syntax.MacroRulesItem); ok {
			checkMacroExport(m)
		}
		return true
	})
	for _, it := range ck.expandedItems {
		if m, ok := it.(*syntax.MacroRulesItem); ok {
			checkMacroExport(m)
		}
	}

	// 2. Check extern crate declarations & #![no_std].
	noStd := hasAttr(f.Attrs, "no_std") || hasAttr(f.Attrs, "no_core")
	externCrates := map[string]bool{
		"std": true, "core": true, "proc_macro": true, "test": true,
	}
	if !noStd {
		externCrates["alloc"] = true
	}
	for _, it := range f.Items {
		if ec, ok := it.(*syntax.ExternCrateItem); ok && ck.in.cfgAttrs(ec.Attrs) {
			name := ec.Name
			if ec.Rename != "" {
				name = ec.Rename
			}
			externCrates[name] = true
		}
	}

	// Build a map of inline module paths -> their child module/type names (for E0255).
	modTree := map[string]map[string]bool{} // modPath -> type-ns item names
	var indexModTree func(prefix string, items []syntax.Item)
	indexModTree = func(prefix string, items []syntax.Item) {
		if modTree[prefix] == nil {
			modTree[prefix] = map[string]bool{}
		}
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.ModItem:
				modTree[prefix][x.Name] = true
				if x.Inline {
					sub := x.Name
					if prefix != "" {
						sub = prefix + "::" + x.Name
					}
					indexModTree(sub, x.Items)
				}
			case *syntax.StructItem:
				modTree[prefix][x.Name] = true
			case *syntax.EnumItem:
				modTree[prefix][x.Name] = true
			case *syntax.TraitItem:
				modTree[prefix][x.Name] = true
			case *syntax.TypeAliasItem:
				modTree[prefix][x.Name] = true
			}
		}
	}
	indexModTree("", f.Items)

	// 3. Per-module checks for E0254, E0255, E0260, E0432, E0405.
	type useEntry struct {
		path   []string
		bind   string
		pos    syntax.Pos
		isGlob bool
	}
	var collectUseEntries func(prefix []string, t *syntax.UseTree, out *[]useEntry)
	collectUseEntries = func(prefix []string, t *syntax.UseTree, out *[]useEntry) {
		if t == nil {
			return
		}
		cur := append(append([]string(nil), prefix...), t.Path...)
		if t.Glob {
			*out = append(*out, useEntry{path: cur, pos: t.Pos, isGlob: true})
			return
		}
		if len(t.Children) > 0 {
			for _, ch := range t.Children {
				collectUseEntries(cur, ch, out)
			}
			return
		}
		if t.Rename == "_" {
			return
		}
		bind := t.Rename
		if bind == "" && len(cur) > 0 {
			bind = cur[len(cur)-1]
			if bind == "self" && len(cur) >= 2 {
				bind = cur[len(cur)-2]
			}
		}
		if bind != "" {
			*out = append(*out, useEntry{path: cur, bind: bind, pos: t.Pos})
		}
	}

	var checkMod func(modPath string, items []syntax.Item, isRoot bool)
	checkMod = func(modPath string, items []syntax.Item, isRoot bool) {
		typeDefs := map[string]syntax.Pos{}
		modDefs := map[string]syntax.Pos{}
		nonModTypeDefs := map[string]bool{}
		var uses []useEntry
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.ModItem:
				typeDefs[x.Name] = x.Pos
				modDefs[x.Name] = x.Pos
				if x.Inline {
					sub := x.Name
					if modPath != "" {
						sub = modPath + "::" + x.Name
					}
					checkMod(sub, x.Items, false)
				}
			case *syntax.StructItem:
				typeDefs[x.Name] = x.Pos
				nonModTypeDefs[x.Name] = true
			case *syntax.EnumItem:
				typeDefs[x.Name] = x.Pos
				nonModTypeDefs[x.Name] = true
			case *syntax.TraitItem:
				typeDefs[x.Name] = x.Pos
				nonModTypeDefs[x.Name] = true
			case *syntax.TypeAliasItem:
				typeDefs[x.Name] = x.Pos
				nonModTypeDefs[x.Name] = true
			case *syntax.UseItem:
				collectUseEntries(nil, x.Tree, &uses)
			}
		}

		// E0260 (edition 2015 implicit extern crate std vs top-level item `mod std` / `struct std`).
		if isRoot && ck.in.g.edition == syntax.Edition2015 && !noStd {
			if pos, ok := typeDefs["std"]; ok {
				ck.errorf(pos, "E0260", "the name `std` is defined multiple times")
			}
		}

		// E0405: inside a non-root module, trait bound `A::Trait` where `A` is a non-module type in this mod.
		if !isRoot {
			checkGenBounds := func(g *syntax.Generics) {
				for _, gp := range g.Params {
					for _, b := range gp.Bounds {
						if b.Trait != nil && !b.Trait.Global && len(b.Trait.Segments) == 2 {
							head := b.Trait.Segments[0].Name
							if nonModTypeDefs[head] {
								ck.errorf(b.Trait.Pos, "E0405", "cannot find trait `%s` in `%s`", b.Trait.Segments[1].Name, head)
							}
						}
					}
				}
			}
			for _, it := range items {
				if !ck.in.cfgAttrs(itemAttrs(it)) {
					continue
				}
				switch x := it.(type) {
				case *syntax.StructItem:
					checkGenBounds(&x.Generics)
				case *syntax.EnumItem:
					checkGenBounds(&x.Generics)
				case *syntax.FnItem:
					checkGenBounds(&x.Sig.Generics)
				case *syntax.TraitItem:
					checkGenBounds(&x.Generics)
				case *syntax.ImplItem:
					checkGenBounds(&x.Generics)
				case *syntax.TypeAliasItem:
					checkGenBounds(&x.Generics)
				}
			}
		}

		for _, u := range uses {
			if u.isGlob {
				continue
			}
			// E0254: edition 2015 `use ... as std;` at crate root.
			if isRoot && ck.in.g.edition == syntax.Edition2015 && !noStd && u.bind == "std" {
				ck.errorf(u.pos, "E0254", "the name `std` is defined multiple times")
				continue
			}
			// E0432: `#![no_std]` + `use alloc::...` without `extern crate alloc;`.
			if noStd && ck.selfContainedFile() && ck.hasRootMain() && !externCrates["alloc"] && len(u.path) >= 1 && u.path[0] == "alloc" {
				ck.errorf(u.pos, "E0432", "unresolved import `alloc`")
				continue
			}
			// E0432: `use std::time::{unknown}`
			if len(u.path) == 3 && (u.path[0] == "std" || u.path[0] == "core") && u.path[1] == "time" && !ltStdTimeExports[u.path[2]] {
				ck.errorf(u.pos, "E0432", "unresolved import `%s`", strings.Join(u.path, "::"))
				continue
			}
			// E0255: root `use std::panic;` vs `#[macro_export] macro_rules! panic`!
			if isRoot {
				if _, hasMac := exportedMacros[u.bind]; hasMac {
					if len(u.path) >= 2 && (u.path[0] == "std" || u.path[0] == "core") && u.path[len(u.path)-1] == u.bind {
						ck.errorf(u.pos, "E0255", "the name `%s` is defined multiple times", u.bind)
						continue
					}
				}
			}
			// E0255: `use` importing a type/mod name that collides with a type/mod item in the same module.
			if defPos, dup := typeDefs[u.bind]; dup {
				// Confirm the imported path actually refers to a type-namespace entity (mod/struct/enum/trait),
				// NOT a function/const/macro (which live in value/macro namespace and do NOT collide with types!).
				if ltUsePathIsTypeNS(u.path, modPath, modTree) {
					ck.errorf(defPos, "E0255", "the name `%s` is defined multiple times", u.bind)
				}
			}
		}
	}
	checkMod("", f.Items, true)

	// E0432: circular import pattern `mod a { pub use crate::X::Y as X; } use a::X;` where `X` is not a direct root item.
	if ck.selfContainedFile() && ck.hasRootMain() {
		rootMod := modTree[""]
		for _, it := range f.Items {
			m, ok := it.(*syntax.ModItem)
			if !ok || !m.Inline || !ck.in.cfgAttrs(m.Attrs) {
				continue
			}
			for _, sub := range m.Items {
				u, ok := sub.(*syntax.UseItem)
				if !ok || !ck.in.cfgAttrs(u.Attrs) {
					continue
				}
				var ue []useEntry
				collectUseEntries(nil, u.Tree, &ue)
				for _, e := range ue {
					if !e.isGlob && len(e.path) >= 3 && e.path[0] == "crate" && e.path[len(e.path)-1] != "self" && e.path[1] == e.bind && !rootMod[e.bind] {
						ck.errorf(e.pos, "E0432", "unresolved import `%s`", strings.Join(e.path, "::"))
					}
				}
			}
		}
	}

	// 4. E0433: edition >= 2018 global path `::local_mod::...` naming a local crate-root module.
	if ck.in.g.edition >= syntax.Edition2018 && ck.closedCrate() && ck.selfContainedFile() && ck.hasRootMain() {
		visitSyntax(f, func(n any) bool {
			if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
				return false
			}
			p, ok := n.(*syntax.Path)
			if !ok || !p.Global || p.QSelf != nil || len(p.Segments) < 2 {
				return true
			}
			head := p.Segments[0].Name
			if head == "" || externCrates[head] {
				return true
			}
			if m, ok := ck.in.g.main.Root.Types[head].(*Module); ok && m.Crate == ck.in.g.main {
				ck.errorf(p.Pos, "E0433", "failed to resolve: could not find `%s` in the list of imported crates", head)
			}
			return true
		})
	}
}

func ltUsePathIsTypeNS(path []string, curMod string, modTree map[string]map[string]bool) bool {
	if len(path) == 0 {
		return false
	}
	last := path[len(path)-1]
	// Case 1: `use self::A;` where `A` is in curMod's type namespace.
	if len(path) == 2 && path[0] == "self" {
		return modTree[curMod][last]
	}
	// Case 2: `use crate::...::X;` -> look up parent module in modTree.
	if len(path) >= 2 && path[0] == "crate" {
		parent := strings.Join(path[1:len(path)-1], "::")
		return modTree[parent][last]
	}
	// Case 3: `use foo::bar;` relative to curMod or root -> check `curMod::foo` or `foo`.
	if len(path) >= 2 && path[0] != "std" && path[0] != "core" && path[0] != "alloc" && path[0] != "super" {
		relParent := strings.Join(path[:len(path)-1], "::")
		if curMod != "" {
			if m := modTree[curMod+"::"+relParent]; m != nil && m[last] {
				return true
			}
		}
		if m := modTree[relParent]; m != nil && m[last] {
			return true
		}
	}
	// Case 4: known std/core type (e.g. `use std::slice::Iter;`).
	if len(path) >= 2 && (path[0] == "std" || path[0] == "core" || path[0] == "alloc") {
		if ltKnownStdTypes[last] {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 15. Calls, Casts, Closures, Negation, Privacy, Drop-borrow, Polymorphic Drop:
//     E0227, E0320, E0525, E0593, E0600, E0605, E0606, E0615, E0616,
//     E0618, E0641, E0644, E0713, E0804
// ---------------------------------------------------------------------------

var ltUnsignedTypes = map[string]bool{
	"u8": true, "u16": true, "u32": true, "u64": true, "u128": true, "usize": true,
}

var ltAutoTraits = map[string]bool{
	"Send": true, "Sync": true, "Unpin": true, "RefUnwindSafe": true, "UnwindSafe": true,
}

var ltStdPrivateFieldTypes = map[string]map[string]bool{
	"Mutex":   {"inner": true, "poison": true, "data": true},
	"RwLock":  {"inner": true, "poison": true, "data": true},
	"RefCell": {"borrow": true, "value": true},
	"Cell":    {"value": true},
}

func (ck *checker) ltCheckCallsCastsClosuresAndDrop(f *syntax.File) {
	// Index traits, structs, enums, functions, impls, Drop types, and consts.
	traits := map[string]*syntax.TraitItem{}
	traitMethods := map[string]map[string]*syntax.FnItem{}
	structs := map[string]*syntax.StructItem{}
	enums := map[string]*syntax.EnumItem{}
	dropTypes := map[string]bool{}
	localFns := map[string]*syntax.FnItem{}
	implMethodArity := map[string]map[string]int{} // TypeName -> fnName -> total param count (incl self)
	constTypes := map[string]syntax.Type{}

	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.TraitItem:
			traits[x.Name] = x
			m := map[string]*syntax.FnItem{}
			for _, sub := range x.Items {
				if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
					m[fn.Name] = fn
				}
			}
			traitMethods[x.Name] = m
		case *syntax.StructItem:
			structs[x.Name] = x
		case *syntax.EnumItem:
			enums[x.Name] = x
		case *syntax.FnItem:
			if _, ok := localFns[x.Name]; !ok {
				localFns[x.Name] = x
			}
		case *syntax.ConstItem:
			if x.Name != "_" && x.Type != nil {
				constTypes[x.Name] = x.Type
			}
		case *syntax.ImplItem:
			if x.Trait != nil && !x.Negative && len(x.Trait.Segments) > 0 {
				if x.Trait.Segments[len(x.Trait.Segments)-1].Name == "Drop" {
					if sn := ltSimpleTypeName(x.SelfTy); sn != "" {
						dropTypes[sn] = true
					}
				}
			}
			if sn := ltSimpleTypeName(x.SelfTy); sn != "" {
				if implMethodArity[sn] == nil {
					implMethodArity[sn] = map[string]int{}
				}
				for _, sub := range x.Items {
					if fn, ok := sub.(*syntax.FnItem); ok && ck.in.cfgAttrs(fn.Attrs) {
						arity := len(fn.Sig.Params)
						if fn.Sig.SelfParam != nil {
							arity++
						}
						implMethodArity[sn][fn.Name] = arity
					}
				}
			}
		}
		return true
	})

	// E0227: ambiguous lifetime bound on `dyn Trait<'a, 'b>` without explicit `+ 'lt`.
	ck.ltCheckAmbigDynLifetimeE0227(f, traits)

	// E0320: polymorphic recursion in generic enum/struct instantiated in code.
	ck.ltCheckPolymorphicRecursionE0320(f, structs, enums)

	// E0606 on const items (`const _: *const Wrapper<dyn Send> = OBJECT as _;`).
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		if c, ok := n.(*syntax.ConstItem); ok && c.Type != nil && c.Value != nil {
			ck.ltCheckCastToTarget(c.Value, c.Type, constTypes, structs, traits, localFns)
		}
		return true
	})

	// Walk all functions/methods (with enclosing impl/trait context).
	var walkItems func(items []syntax.Item, selfName string, curTrait *syntax.TraitItem)
	walkItems = func(items []syntax.Item, selfName string, curTrait *syntax.TraitItem) {
		for _, it := range items {
			if !ck.in.cfgAttrs(itemAttrs(it)) {
				continue
			}
			switch x := it.(type) {
			case *syntax.ModItem:
				if x.Inline {
					walkItems(x.Items, "", nil)
				}
			case *syntax.ImplItem:
				walkItems(x.Items, ltSimpleTypeName(x.SelfTy), nil)
			case *syntax.TraitItem:
				walkItems(x.Items, "", x)
			case *syntax.FnItem:
				if x.Body != nil {
					ck.ltCheckFnCallsCastsDrop(x, selfName, curTrait, traits, traitMethods, structs, enums, dropTypes, localFns, implMethodArity, constTypes)
				}
			}
		}
	}
	walkItems(f.Items, "", nil)
	// E0080: associated const inside an impl with impossible `&mut T: Copy` where bound.
	// E0507: cyclic `impl Copy for S where S: Copy` + `*self` in `impl Clone for S`.
	// E0596: trait default method `&mut self` calling sized-blanket `&mut self` method.
	// E0792: recursive call `f::<Concrete>(...)` inside `fn f<T>(...) -> impl Trait`.
	ck.ltCheckTailExtra(f, traits, traitMethods)
}

func (ck *checker) ltCheckTailExtra(f *syntax.File, traits map[string]*syntax.TraitItem, traitMethods map[string]map[string]*syntax.FnItem) {
	// Collect cyclic Copy types and sized-blanket `&mut self` trait methods.
	cyclicCopy := map[string]bool{}
	sizedBlanketMutMethods := map[string]bool{}
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		im, ok := n.(*syntax.ImplItem)
		if !ok {
			return true
		}
		// E0080: impl with impossible `where &mut T: Copy` defining a const.
		hasImpossibleMutCopy := false
		for _, wp := range im.Generics.Where {
			if rt, ok := unparenType(wp.Type).(*syntax.RefType); ok && rt.Mut {
				for _, b := range wp.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Copy" {
						hasImpossibleMutCopy = true
					}
				}
			}
		}
		if hasImpossibleMutCopy {
			for _, sub := range im.Items {
				if c, ok := sub.(*syntax.ConstItem); ok && ck.in.cfgAttrs(c.Attrs) {
					ck.errorf(c.Pos, "E0080", "entering unreachable code")
				}
			}
		}
		if im.Trait != nil && !im.Negative && len(im.Trait.Segments) > 0 {
			trName := im.Trait.Segments[len(im.Trait.Segments)-1].Name
			// Detect cyclic `impl Copy for S<...> where S<...>: Copy`.
			if trName == "Copy" {
				sn := ltSimpleTypeName(im.SelfTy)
				if sn != "" {
					for _, wp := range im.Generics.Where {
						if ltSimpleTypeName(wp.Type) == sn {
							for _, b := range wp.Bounds {
								if b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Copy" {
									cyclicCopy[sn] = true
								}
							}
						}
					}
				}
			}
			// Detect sized blanket `impl<T> Trait for T` (where T does not have ?Sized) with `&mut self` methods.
			if pt, ok := unparenType(im.SelfTy).(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) == 1 {
				tn := pt.Path.Segments[0].Name
				isSizedParam := false
				for _, gp := range im.Generics.Params {
					if gp.Kind == syntax.TypeParam && gp.Name == tn {
						isSizedParam = true
						for _, b := range gp.Bounds {
							if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
								isSizedParam = false
							}
						}
					}
				}
				if isSizedParam {
					for _, wp := range im.Generics.Where {
						if ltSimpleTypeName(wp.Type) == tn {
							for _, b := range wp.Bounds {
								if b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
									isSizedParam = false
								}
							}
						}
					}
				}
				if isSizedParam {
					for _, mfn := range traitMethods[trName] {
						if mfn.Sig.SelfParam != nil && mfn.Sig.SelfParam.Ref && mfn.Sig.SelfParam.Mut {
							sizedBlanketMutMethods[mfn.Name] = true
						}
					}
				}
			}
		}
		return true
	})

	// Check E0507 (*self in Clone for cyclicCopy), E0596 (trait default &mut self calling sized blanket &mut self),
	// and E0792 (recursive concrete turbofish in generic `-> impl Trait` fn).
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.ImplItem:
			if x.Trait != nil && len(x.Trait.Segments) > 0 && x.Trait.Segments[len(x.Trait.Segments)-1].Name == "Clone" {
				if sn := ltSimpleTypeName(x.SelfTy); cyclicCopy[sn] {
					for _, sub := range x.Items {
						if fn, ok := sub.(*syntax.FnItem); ok && fn.Name == "clone" && fn.Body != nil {
							visitSyntax(fn.Body, func(sub2 any) bool {
								if ue, ok := sub2.(*syntax.UnaryExpr); ok && ue.Op == "*" {
									if pe, ok := ue.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self" {
										ck.errorf(ue.Pos, "E0507", "cannot move out of `*self` which is behind a shared reference")
									}
								}
								return true
							})
						}
					}
				}
			}
		case *syntax.TraitItem:
			if len(sizedBlanketMutMethods) == 0 {
				return true
			}
			// Check if trait has `Sized` supertrait (if so, Self IS Sized and self.modify() works!).
			hasSizedSuper := false
			for _, b := range x.Supertraits {
				if !b.Maybe && b.Trait != nil && len(b.Trait.Segments) > 0 && b.Trait.Segments[len(b.Trait.Segments)-1].Name == "Sized" {
					hasSizedSuper = true
				}
			}
			if hasSizedSuper {
				return true
			}
			ownTraitMethods := map[string]bool{}
			for _, sub := range x.Items {
				if fn, ok := sub.(*syntax.FnItem); ok {
					ownTraitMethods[fn.Name] = true
				}
			}
			for _, sub := range x.Items {
				fn, ok := sub.(*syntax.FnItem)
				if !ok || !ck.in.cfgAttrs(fn.Attrs) || fn.Body == nil || fn.Sig.SelfParam == nil {
					continue
				}
				if fn.Sig.SelfParam.Ref && fn.Sig.SelfParam.Mut {
					visitSyntax(fn.Body, func(sub2 any) bool {
						if mc, ok := sub2.(*syntax.MethodCallExpr); ok && sizedBlanketMutMethods[mc.Method] && !ownTraitMethods[mc.Method] {
							if pe, ok := mc.Recv.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self" {
								ck.errorf(mc.Pos, "E0596", "cannot borrow `self` as mutable, as it is not declared as mutable")
							}
						}
						return true
					})
				}
			}
		case *syntax.FnItem:
			if x.Body == nil || x.Sig.Ret == nil || len(x.Sig.Generics.Params) == 0 {
				return true
			}
			if _, isImplRet := unparenType(x.Sig.Ret).(*syntax.ImplTraitType); !isImplRet {
				return true
			}
			tyParams := map[string]bool{}
			for _, gp := range x.Sig.Generics.Params {
				if gp.Kind == syntax.TypeParam {
					tyParams[gp.Name] = true
				}
			}
			if len(tyParams) == 0 {
				return true
			}
			visitSyntax(x.Body, func(sub any) bool {
				if ce, ok := sub.(*syntax.CallExpr); ok {
					if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == x.Name {
						seg := pe.Path.Segments[0]
						if seg.Args != nil {
							for _, ga := range seg.Args.Args {
								if ga.Type != nil {
									if tn := ltSimpleTypeName(ga.Type); tn != "" && !tyParams[tn] {
										ck.errorf(ce.Pos, "E0792", "expected generic type parameter, found `%s`", tn)
										return false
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
}

func (ck *checker) ltCheckAmbigDynLifetimeE0227(f *syntax.File, traits map[string]*syntax.TraitItem) {
	// Helper: for a trait `T<'p0, 'p1>`, find which lifetime parameter indices appear as direct/supertrait outlives bounds.
	var collectLtBounds func(trName string, args []string, out map[string]bool, depth int)
	collectLtBounds = func(trName string, args []string, out map[string]bool, depth int) {
		if depth > 8 {
			return
		}
		tr := traits[trName]
		if tr == nil {
			return
		}
		// Map trait's lifetime param names to actual args.
		ltMap := map[string]string{}
		li := 0
		for _, gp := range tr.Generics.Params {
			if gp.Kind == syntax.LifetimeParam {
				if li < len(args) {
					ltMap[gp.Name] = args[li]
				}
				li++
			}
		}
		for _, b := range tr.Supertraits {
			if b.Lifetime != "" && b.Lifetime != "use" {
				if actual, ok := ltMap[b.Lifetime]; ok {
					out[actual] = true
				}
			} else if b.Trait != nil && len(b.Trait.Segments) > 0 {
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				var subArgs []string
				if seg.Args != nil {
					for _, ga := range seg.Args.Args {
						if ga.Lifetime != "" {
							if actual, ok := ltMap[ga.Lifetime]; ok {
								subArgs = append(subArgs, actual)
							} else {
								subArgs = append(subArgs, ga.Lifetime)
							}
						}
					}
				}
				collectLtBounds(seg.Name, subArgs, out, depth+1)
			}
		}
	}

	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		dt, ok := n.(*syntax.DynTraitType)
		if !ok {
			return true
		}
		// Only when NO explicit lifetime bound is written on the dyn object.
		for _, b := range dt.Bounds {
			if b.Lifetime != "" && b.Lifetime != "use" {
				return true
			}
		}
		implied := map[string]bool{}
		for _, b := range dt.Bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				var args []string
				if seg.Args != nil {
					for _, ga := range seg.Args.Args {
						if ga.Lifetime != "" {
							args = append(args, ga.Lifetime)
						}
					}
				}
				collectLtBounds(seg.Name, args, implied, 0)
			}
		}
		if len(implied) >= 2 {
			ck.errorf(dt.Pos, "E0227", "ambiguous lifetime bound, explicit lifetime bound required")
		}
		return true
	})
}

func (ck *checker) ltCheckPolymorphicRecursionE0320(f *syntax.File, structs map[string]*syntax.StructItem, enums map[string]*syntax.EnumItem) {
	// Detect generic enum/struct `T<A>` whose field contains `T<Wrapper<A>>` (non-regular recursion).
	nonRegular := map[string]bool{}
	checkDef := func(name string, gen *syntax.Generics, fields []syntax.Field) {
		tyParams := map[string]bool{}
		for _, gp := range gen.Params {
			if gp.Kind == syntax.TypeParam {
				tyParams[gp.Name] = true
			}
		}
		if len(tyParams) == 0 {
			return
		}
		for _, fld := range fields {
			if !ck.in.cfgAttrs(fld.Attrs) || fld.Type == nil {
				continue
			}
			visitSyntax(fld.Type, func(n any) bool {
				pt, ok := n.(*syntax.PathType)
				if !ok || pt.Path == nil || pt.Path.Global || len(pt.Path.Segments) != 1 {
					return true
				}
				seg := pt.Path.Segments[0]
				if seg.Name == name && seg.Args != nil {
					for _, ga := range seg.Args.Args {
						if ga.Type == nil {
							continue
						}
						// If the type argument is NOT a bare type param, AND mentions one of tyParams (e.g. `Node<T>`), it's polymorphic recursion!
						at := unparenType(ga.Type)
						isBareParam := false
						if apt, ok := at.(*syntax.PathType); ok && apt.Path != nil && len(apt.Path.Segments) == 1 && tyParams[apt.Path.Segments[0].Name] {
							isBareParam = true
						}
						if !isBareParam && ltTypeMentionsGeneric(at, tyParams, nil) {
							nonRegular[name] = true
							return false
						}
					}
				}
				return true
			})
		}
	}
	for name, st := range structs {
		checkDef(name, &st.Generics, st.Fields)
	}
	for name, en := range enums {
		var allF []syntax.Field
		for _, v := range en.Variants {
			if ck.in.cfgAttrs(v.Attrs) {
				allF = append(allF, v.Fields...)
			}
		}
		checkDef(name, &en.Generics, allF)
	}
	if len(nonRegular) == 0 {
		return
	}
	// Propagate through wrapper enums/structs (`enum Wrapper<T> { Other(FingerTree<T>) }`).
	changed := true
	for changed {
		changed = false
		for name, en := range enums {
			if nonRegular[name] {
				continue
			}
			for _, v := range en.Variants {
				for _, fld := range v.Fields {
					if fld.Type != nil {
						visitSyntax(fld.Type, func(n any) bool {
							if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil && len(pt.Path.Segments) > 0 {
								if nonRegular[pt.Path.Segments[len(pt.Path.Segments)-1].Name] {
									nonRegular[name] = true
									changed = true
									return false
								}
							}
							return true
						})
					}
				}
			}
		}
	}
	// Report E0320 when any non-regular type is instantiated inside a function body.
	visitSyntax(f, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		fn, ok := n.(*syntax.FnItem)
		if !ok || fn.Body == nil {
			return true
		}
		visitSyntax(fn.Body, func(sub any) bool {
			if pe, ok := sub.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 1 {
				if nonRegular[pe.Path.Segments[0].Name] {
					ck.errorf(pe.Path.Pos, "E0320", "overflow while adding drop-check rules for `%s`", pe.Path.Segments[0].Name)
					return false
				}
			}
			return true
		})
		return true
	})
}

func (ck *checker) ltCheckFnCallsCastsDrop(
	fn *syntax.FnItem,
	selfName string,
	curTrait *syntax.TraitItem,
	traits map[string]*syntax.TraitItem,
	traitMethods map[string]map[string]*syntax.FnItem,
	structs map[string]*syntax.StructItem,
	enums map[string]*syntax.EnumItem,
	dropTypes map[string]bool,
	localFns map[string]*syntax.FnItem,
	implMethodArity map[string]map[string]int,
	constTypes map[string]syntax.Type,
) {
	varTypes := map[string]syntax.Type{}
	for k, v := range constTypes {
		varTypes[k] = v
	}
	// Track locals coming from `Box::into_raw(fn_returning_impl_trait())` for E0606.
	opaquePtrOrigin := map[string]string{}
	// Track locals holding non-Copy array (`[format!(...), ...]`) and closures moving out of them for E0525.
	nonCopyArrays := map[string]bool{}
	fnOnceClosures := map[string]syntax.Pos{}
	// Track owned parameters whose type implements Drop and holds `&mut` (for E0713).
	dropMutParams := map[string]bool{}

	for _, p := range fn.Sig.Params {
		if ip, ok := p.Pat.(*syntax.IdentPat); ok && ip.Name != "_" && p.Type != nil {
			varTypes[ip.Name] = p.Type
			if ltIsDropHoldingMutRef(p.Type, structs, enums, dropTypes) {
				dropMutParams[ip.Name] = true
			}
		}
	}

	// E0713: function takes owned Drop param holding `&mut` and returns a reference borrowed from it.
	if len(dropMutParams) > 0 && fn.Sig.Ret != nil && ltTypeContainsRef(fn.Sig.Ret) {
		// Check if body borrows/reborrows from a dropMutParam into a return/tail expression or `ref mut` binding!
		visitSyntax(fn.Body, func(n any) bool {
			switch x := n.(type) {
			case *syntax.RefExpr:
				// `&*v.0` or `&mut *v.0`
				if ue, ok := x.X.(*syntax.UnaryExpr); ok && ue.Op == "*" {
					if fe, ok := ue.X.(*syntax.FieldExpr); ok {
						if pe, ok := fe.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && dropMutParams[pe.Path.Segments[0].Name] {
							ck.errorf(x.Pos, "E0713", "borrow may still be in use when destructor runs")
						}
					}
				}
			case *syntax.MatchExpr:
				if pe, ok := x.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && dropMutParams[pe.Path.Segments[0].Name] {
					for _, arm := range x.Arms {
						// `DropOption::Some(&mut ref mut r)` or `Some(DropOption::Some(&mut ref mut r))`
						visitSyntax(arm.Pat, func(pn any) bool {
							if rp, ok := pn.(*syntax.RefPat); ok && rp.Mut {
								if ip, ok := rp.Elem.(*syntax.IdentPat); ok && ip.ByRef {
									ck.errorf(ip.Pos, "E0713", "borrow may still be in use when destructor runs")
								}
							}
							return true
						})
					}
				}
			}
			return true
		})
	}

	// Walk statements and expressions in fn.Body.
	visitSyntax(fn.Body, func(n any) bool {
		if it, ok := n.(syntax.Item); ok && !ck.in.cfgAttrs(itemAttrs(it)) {
			return false
		}
		switch x := n.(type) {
		case *syntax.ConstItem:
			if x.Type != nil && x.Value != nil {
				ck.ltCheckCastToTarget(x.Value, x.Type, varTypes, structs, traits, localFns)
			}
		case *syntax.LetStmt:
			if !ck.in.cfgAttrs(x.Attrs) {
				return false
			}
			// E0600: `let x: u32 = -1;`
			if x.Type != nil && x.Init != nil {
				if uName := ltUnsignedTypeName(x.Type); uName != "" && ltIsNegUnsuffixedInt(x.Init) {
					ck.errorf(x.Init.ExprPos(), "E0600", "cannot apply unary operator `-` to type `%s`", uName)
				}
			}
			// E0641: `let x: *const _ = 0 as _;` or `let mut y = 0 as *const _;`
			if x.Init != nil {
				ck.ltCheckAmbigRawPtrCastE0641(x.Type, x.Init)
			}
			// E0605 / E0606 / E0804 when let has explicit target type.
			if x.Type != nil && x.Init != nil {
				ck.ltCheckCastToTarget(x.Init, x.Type, varTypes, structs, traits, localFns)
			}
			if ip, ok := x.Pat.(*syntax.IdentPat); ok && ip.Name != "_" {
				if x.Type != nil {
					varTypes[ip.Name] = x.Type
				} else if x.Init != nil {
					if orig := ltCallReturnOpaqueFn(x.Init, localFns); orig != "" {
						opaquePtrOrigin[ip.Name] = orig
					}
					if ce, ok := x.Init.(*syntax.CallExpr); ok {
						if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
							if callee, ok := localFns[pe.Path.Segments[0].Name]; ok && callee.Sig.Ret != nil {
								varTypes[ip.Name] = callee.Sig.Ret
							}
						}
					}
				}
				// Track `let f_raw = Box::into_raw(f);`
				if x.Init != nil {
					if ce, ok := x.Init.(*syntax.CallExpr); ok && len(ce.Args) == 1 {
						if pe, ok := ce.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 2 && pe.Path.Segments[0].Name == "Box" && pe.Path.Segments[1].Name == "into_raw" {
							if ape, ok := ce.Args[0].(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
								if orig, ok := opaquePtrOrigin[ape.Path.Segments[0].Name]; ok {
									opaquePtrOrigin[ip.Name] = orig
								}
							}
						}
					}
					// Track non-Copy array `let s = [format!("s"), ...];`
					if ae, ok := x.Init.(*syntax.ArrayExpr); ok && len(ae.Elems) > 0 {
						if ltExprIsNonCopyStringOrVec(ae.Elems[0]) {
							nonCopyArrays[ip.Name] = true
						}
					}
					// Track closure `let c = || { let [_, _s] = s; };` moving out of nonCopyArrays.
					if cl, ok := x.Init.(*syntax.ClosureExpr); ok {
						if ltClosureMovesOutOf(cl, nonCopyArrays) {
							fnOnceClosures[ip.Name] = cl.Pos
						}
					}
				}
			}
		case *syntax.AssignExpr:
			// E0606: `b_raw = f_raw as *mut _;` where b_raw and f_raw come from distinct `impl Trait` fns!
			if x.Op == "=" {
				if lpe, ok := x.L.(*syntax.PathExpr); ok && lpe.Path != nil && len(lpe.Path.Segments) == 1 {
					if bOrig, ok := opaquePtrOrigin[lpe.Path.Segments[0].Name]; ok {
						if ce, ok := x.R.(*syntax.CastExpr); ok {
							if rpe, ok := ce.X.(*syntax.PathExpr); ok && rpe.Path != nil && len(rpe.Path.Segments) == 1 {
								if fOrig, ok := opaquePtrOrigin[rpe.Path.Segments[0].Name]; ok && fOrig != bOrig {
									ck.errorf(ce.Pos, "E0606", "casting between differing opaque types is invalid")
								}
							}
						}
					}
				}
			}
		case *syntax.UnaryExpr:
			// E0600: `-1u32`, `-1usize`
			if x.Op == "-" {
				if lit, ok := x.X.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && ltUnsignedTypes[lit.Suffix] {
					ck.errorf(x.Pos, "E0600", "cannot apply unary operator `-` to type `%s`", lit.Suffix)
				}
			}
		case *syntax.CastExpr:
			// E0600: `-1 as usize` or `(-1) as usize`
			if uName := ltUnsignedTypeName(x.Type); uName != "" && ltIsNegUnsuffixedInt(x.X) {
				ck.errorf(x.Pos, "E0600", "cannot apply unary operator `-` to type `%s`", uName)
			}
			// E0804 / E0605 / E0606 on explicit casts (including `x as _` in tail return of fn!).
			targetTy := x.Type
			if _, isInfer := unparenType(targetTy).(*syntax.InferType); isInfer && fn.Sig.Ret != nil {
				// Only use fn.Sig.Ret if x is the tail expression of fn.Body!
				if ltIsTailExpr(fn.Body, x) {
					targetTy = fn.Sig.Ret
				}
			}
			ck.ltCheckCastToTarget(x, targetTy, varTypes, structs, traits, localFns)
		case *syntax.FieldExpr:
			// E0615: `res.get` where `res: Box<dyn Trait>` / `&dyn Trait` and `Trait` has method `get`.
			if pe, ok := x.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
				if vt := varTypes[pe.Path.Segments[0].Name]; vt != nil {
					if dynTr := ltDynTraitName(vt); dynTr != "" {
						if m := traitMethods[dynTr]; m != nil && m[x.Name] != nil {
							ck.errorf(x.Pos, "E0615", "attempted to take value of method `%s` on type `dyn %s`", x.Name, dynTr)
						}
					}
				}
			}
			// E0616: private field access on std wrapper struct (`test.comps.inner` where `comps: Mutex<...>`).
			if recvTy := ltExprKnownType(x.X, varTypes, structs); recvTy != nil {
				if tn := ltSimpleTypeName(recvTy); tn != "" {
					if priv := ltStdPrivateFieldTypes[tn]; priv != nil && priv[x.Name] {
						ck.errorf(x.Pos, "E0616", "field `%s` of struct `%s` is private", x.Name, tn)
					}
				}
			}
		case *syntax.CallExpr:
			// E0618: calling `(return)(...)`, `(break)(...)`, `(continue)(...)`.
			callee := x.Fn
			for {
				if pe, ok := callee.(*syntax.ParenExpr); ok {
					callee = pe.X
				} else {
					break
				}
			}
			switch c := callee.(type) {
			case *syntax.ReturnExpr, *syntax.BreakExpr, *syntax.ContinueExpr:
				ck.errorf(x.Pos, "E0618", "expected function, found `!`")
			case *syntax.MethodCallExpr:
				// E0618: `(it.0.take())()` where `it.0` is `Cell<Option<...>>`!
				if c.Method == "take" && len(c.Args) == 0 {
					if rt := ltExprKnownType(c.Recv, varTypes, structs); rt != nil {
						if ltIsCellOfOption(rt) {
							ck.errorf(x.Pos, "E0618", "expected function, found `Option<_>`")
						}
					}
				}
			case *syntax.CallExpr:
				// E0618: `get_function()()` where `get_function` returns `&dyn Fn() -> dyn Trait` (unsized return)!
				if pe, ok := c.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if fdef, ok := localFns[pe.Path.Segments[0].Name]; ok && fdef.Sig.Ret != nil {
						if ltReturnsDynFnWithUnsizedRet(fdef.Sig.Ret) {
							ck.errorf(x.Pos, "E0618", "expected function, found `&dyn Fn() -> dyn ...`")
						}
					}
				}
			case *syntax.PathExpr:
				// E0644 (cyclic closure sig) & E0525 (FnOnce closure passed to Fn/FnMut param).
				if c.Path != nil && len(c.Path.Segments) == 1 {
					if fdef, ok := localFns[c.Path.Segments[0].Name]; ok {
						for i, arg := range x.Args {
							if i >= len(fdef.Sig.Params) {
								break
							}
							paramTyName := ltSimpleTypeName(fdef.Sig.Params[i].Type)
							if paramTyName == "" {
								continue
							}
							// E0644: closure passed to `F: Fn*(...F...)`.
							if _, isCl := arg.(*syntax.ClosureExpr); isCl {
								if ltParamHasCyclicFnBound(fdef, paramTyName) {
									ck.errorf(arg.ExprPos(), "E0644", "closure/coroutine type that references itself")
								}
							}
							// E0525: FnOnce closure passed to `F: Fn(...)` or `F: FnMut(...)`.
							if ape, ok := arg.(*syntax.PathExpr); ok && ape.Path != nil && len(ape.Path.Segments) == 1 {
								if clPos, isOnce := fnOnceClosures[ape.Path.Segments[0].Name]; isOnce {
									if ltParamRequiresFnOrFnMut(fdef, paramTyName) {
										ck.errorf(clPos, "E0525", "expected a closure that implements the `Fn` trait, but this closure only implements `FnOnce`")
									}
								}
							}
						}
					}
				}
			}
		case *syntax.MethodCallExpr:
			// E0593: `.map(arg)` on Option/Result/Iterator where arg is a closure or local fn/method taking != 1 argument!
			if x.Method == "map" && len(x.Args) == 1 && ltIsStdMapReceiver(x.Recv, varTypes, structs, selfName) {
				switch arg := x.Args[0].(type) {
				case *syntax.ClosureExpr:
					if len(arg.Params) != 1 {
						ck.errorf(arg.Pos, "E0593", "closure is expected to take 1 argument, but it takes %d arguments", len(arg.Params))
					}
				case *syntax.PathExpr:
					if arg.Path != nil && arg.Path.QSelf == nil && len(arg.Path.Segments) == 2 {
						head := arg.Path.Segments[0].Name
						mName := arg.Path.Segments[1].Name
						if head == "Self" {
							if curTrait != nil {
								if m := traitMethods[curTrait.Name]; m != nil && m[mName] != nil {
									arity := len(m[mName].Sig.Params)
									if m[mName].Sig.SelfParam != nil {
										arity++
									}
									if arity != 1 {
										ck.errorf(arg.Pos, "E0593", "function is expected to take 1 argument, but it takes %d arguments", arity)
									}
								}
							} else if selfName != "" {
								head = selfName
							}
						}
						if m := implMethodArity[head]; m != nil {
							if arity, ok := m[mName]; ok && arity != 1 {
								ck.errorf(arg.Pos, "E0593", "function is expected to take 1 argument, but it takes %d arguments", arity)
							}
						}
					}
				}
			}
		}
		return true
	})
}

func ltIsTailExpr(blk *syntax.BlockExpr, target syntax.Expr) bool {
	if blk == nil || len(blk.Stmts) == 0 {
		return false
	}
	if es, ok := blk.Stmts[len(blk.Stmts)-1].(*syntax.ExprStmt); ok && !es.Semi {
		return es.Expr == target
	}
	return false
}

func ltUnsignedTypeName(t syntax.Type) string {
	if pt, ok := unparenType(t).(*syntax.PathType); ok && pt.Path != nil && pt.Path.QSelf == nil && len(pt.Path.Segments) == 1 {
		if ltUnsignedTypes[pt.Path.Segments[0].Name] {
			return pt.Path.Segments[0].Name
		}
	}
	return ""
}

func ltIsNegUnsuffixedInt(e syntax.Expr) bool {
	for {
		if pe, ok := e.(*syntax.ParenExpr); ok {
			e = pe.X
		} else {
			break
		}
	}
	ue, ok := e.(*syntax.UnaryExpr)
	if !ok || ue.Op != "-" {
		return false
	}
	if lit, ok := ue.X.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt && lit.Suffix == "" {
		return true
	}
	return false
}

func (ck *checker) ltCheckAmbigRawPtrCastE0641(annot syntax.Type, init syntax.Expr) {
	ce, ok := init.(*syntax.CastExpr)
	if !ok {
		return
	}
	// Check if LHS of cast is an integer literal (or chain ending in raw ptr with `_`).
	isIntLit := false
	if lit, ok := ce.X.(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt {
		isIntLit = true
	}
	// Case A: `let x: *const _ = 0 as _;` or `let x: *const _ = 0 as *const _;`
	if annot != nil {
		if ptr, ok := unparenType(annot).(*syntax.PtrType); ok {
			if _, isInf := unparenType(ptr.Elem).(*syntax.InferType); isInf && isIntLit {
				if _, isInf2 := unparenType(ce.Type).(*syntax.InferType); isInf2 {
					ck.errorf(ce.Pos, "E0641", "cannot cast to a pointer of an unknown kind")
					return
				}
				if ptr2, ok := unparenType(ce.Type).(*syntax.PtrType); ok {
					if _, isInf2 := unparenType(ptr2.Elem).(*syntax.InferType); isInf2 {
						ck.errorf(ce.Pos, "E0641", "cannot cast to a pointer of an unknown kind")
						return
					}
				}
			}
		}
		return
	}
	// Case B: unannotated `let mut y = 0 as *const _;` or `let x = 0 as *const i32 as *const _ as *mut _;`
	if ptr, ok := unparenType(ce.Type).(*syntax.PtrType); ok {
		if _, isInf := unparenType(ptr.Elem).(*syntax.InferType); isInf {
			if isIntLit {
				ck.errorf(ce.Pos, "E0641", "cannot cast to a pointer of an unknown kind")
				return
			}
			// Nested `0 as *const i32 as *const _ as *mut _` (only when the chain starts from an integer literal).
			if inner, ok := ce.X.(*syntax.CastExpr); ok {
				base := inner.X
				for {
					if c2, ok := unparenExpr(base).(*syntax.CastExpr); ok {
						base = c2.X
						continue
					}
					break
				}
				if lit, ok := unparenExpr(base).(*syntax.LitExpr); ok && lit.Kind == syntax.LitInt {
					if ptr2, ok := unparenType(inner.Type).(*syntax.PtrType); ok {
						if _, isInf2 := unparenType(ptr2.Elem).(*syntax.InferType); isInf2 {
							ck.errorf(inner.Pos, "E0641", "cannot cast to a pointer of an unknown kind")
						}
					}
				}
			}
		}
	}
}

func (ck *checker) ltCheckCastToTarget(expr syntax.Expr, targetTy syntax.Type, varTypes map[string]syntax.Type, structs map[string]*syntax.StructItem, traits map[string]*syntax.TraitItem, localFns map[string]*syntax.FnItem) {
	ce, ok := expr.(*syntax.CastExpr)
	if !ok || targetTy == nil {
		return
	}
	dst := unparenType(targetTy)
	// E0605: `&my_fn as _` with target `&fn(...)` (non-primitive cast of `&fn_item` to `&fn_ptr`).
	if rt, ok := dst.(*syntax.RefType); ok {
		if _, isFnPtr := unparenType(rt.Elem).(*syntax.FnPtrType); isFnPtr {
			if re, ok := ce.X.(*syntax.RefExpr); ok {
				if pe, ok := re.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
					if _, isFn := localFns[pe.Path.Segments[0].Name]; isFn {
						ck.errorf(ce.Pos, "E0605", "non-primitive cast")
						return
					}
				}
			}
		}
	}

	// Look up source expression's known type.
	var srcTy syntax.Type
	if pe, ok := ce.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 {
		srcTy = varTypes[pe.Path.Segments[0].Name]
	}
	if srcTy == nil {
		return
	}
	src := unparenType(srcTy)

	// E0804 & E0606: raw pointer cast from `*const/*mut dyn ...`
	if sPtr, ok := src.(*syntax.PtrType); ok {
		if dPtr, ok := dst.(*syntax.PtrType); ok {
			sDyn, sIsDyn := unparenType(sPtr.Elem).(*syntax.DynTraitType)
			if sIsDyn {
				// E0804: adding an auto trait (`Send`, `Sync`, `Unpin`) to a dyn bound WITH a principal trait via pointer cast.
				sHasPrincipal := false
				srcBounds := map[string]bool{}
				for _, b := range sDyn.Bounds {
					if b.Trait != nil && len(b.Trait.Segments) > 0 {
						tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
						srcBounds[tn] = true
						if !ltAutoTraits[tn] {
							sHasPrincipal = true
						}
					}
				}
				if sHasPrincipal {
					if dDyn, dIsDyn := unparenType(dPtr.Elem).(*syntax.DynTraitType); dIsDyn {
						for _, b := range dDyn.Bounds {
							if b.Trait != nil && len(b.Trait.Segments) > 0 {
								tn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
								if ltAutoTraits[tn] && !srcBounds[tn] {
									ck.errorf(ce.Pos, "E0804", "cannot add auto trait `%s` to dyn bound via pointer cast", tn)
									return
								}
							}
						}
					}
					// E0606: `*const (dyn Trait + Send)` -> `*const Wrapper<dyn Send>` (dropping principal trait inside wrapper).
					if dPt, ok := unparenType(dPtr.Elem).(*syntax.PathType); ok && dPt.Path != nil && len(dPt.Path.Segments) == 1 {
						seg := dPt.Path.Segments[0]
						if _, isLocalStruct := structs[seg.Name]; isLocalStruct && seg.Args != nil {
							for _, ga := range seg.Args.Args {
								if ga.Type != nil {
									if innerDyn, ok := unparenType(ga.Type).(*syntax.DynTraitType); ok {
										dHasPrincipal := false
										for _, b := range innerDyn.Bounds {
											if b.Trait != nil && len(b.Trait.Segments) > 0 && !ltAutoTraits[b.Trait.Segments[len(b.Trait.Segments)-1].Name] {
												dHasPrincipal = true
											}
										}
										if !dHasPrincipal {
											ck.errorf(ce.Pos, "E0606", "casting raw dyn pointer to wrapped struct pointer is invalid")
											return
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}

	// E0605: trait upcasting `&dyn Foo<T>` -> `&dyn Bar<U>` where `Foo<T>: Bar<A> + Bar<B>`.
	if sRef, ok := src.(*syntax.RefType); ok {
		if dRef, ok := dst.(*syntax.RefType); ok {
			sDyn, sOK := unparenType(sRef.Elem).(*syntax.DynTraitType)
			dDyn, dOK := unparenType(dRef.Elem).(*syntax.DynTraitType)
			if sOK && dOK && len(sDyn.Bounds) >= 1 && len(dDyn.Bounds) >= 1 && sDyn.Bounds[0].Trait != nil && dDyn.Bounds[0].Trait != nil {
				sSeg := sDyn.Bounds[0].Trait.Segments[len(sDyn.Bounds[0].Trait.Segments)-1]
				dSeg := dDyn.Bounds[0].Trait.Segments[len(dDyn.Bounds[0].Trait.Segments)-1]
				if sSeg.Name != dSeg.Name {
					if sTr := traits[sSeg.Name]; sTr != nil && dSeg.Args != nil && len(dSeg.Args.Args) == 1 && dSeg.Args.Args[0].Type != nil {
						// Map sTr's type params to sSeg's type args.
						paramSub := map[string]string{}
						if sSeg.Args != nil {
							ti := 0
							for _, gp := range sTr.Generics.Params {
								if gp.Kind == syntax.TypeParam {
									for ti < len(sSeg.Args.Args) && sSeg.Args.Args[ti].Type == nil {
										ti++
									}
									if ti < len(sSeg.Args.Args) {
										paramSub[gp.Name] = ltSimpleTypeName(sSeg.Args.Args[ti].Type)
										ti++
									}
								}
							}
						}
						// Collect all direct supertraits named dSeg.Name and their instantiated 1st arg.
						var candArgs []string
						for _, sb := range sTr.Supertraits {
							if sb.Trait != nil && len(sb.Trait.Segments) > 0 {
								ss := sb.Trait.Segments[len(sb.Trait.Segments)-1]
								if ss.Name == dSeg.Name && ss.Args != nil && len(ss.Args.Args) == 1 && ss.Args.Args[0].Type != nil {
									an := ltSimpleTypeName(ss.Args.Args[0].Type)
									if sub, ok := paramSub[an]; ok && sub != "" {
										an = sub
									}
									candArgs = append(candArgs, an)
								}
							}
						}
						if len(candArgs) >= 1 {
							dstArg := unparenType(dSeg.Args.Args[0].Type)
							if _, isInf := dstArg.(*syntax.InferType); isInf {
								// Ambiguous if >= 2 distinct candidate args (e.g. Bar<i32> and Bar<u32>).
								distinct := map[string]bool{}
								for _, ca := range candArgs {
									if ca != "" {
										distinct[ca] = true
									}
								}
								if len(distinct) >= 2 {
									ck.errorf(ce.Pos, "E0605", "non-primitive cast")
								}
							} else if dstName := ltSimpleTypeName(dstArg); dstName != "" {
								matched := false
								for _, ca := range candArgs {
									if ca == dstName || ca == "" {
										matched = true
										break
									}
								}
								if !matched {
									ck.errorf(ce.Pos, "E0605", "non-primitive cast")
								}
							}
						}
					}
				}
			}
		}
	}
}

func ltExprKnownType(e syntax.Expr, varTypes map[string]syntax.Type, structs map[string]*syntax.StructItem) syntax.Type {
	if e == nil {
		return nil
	}
	switch x := e.(type) {
	case *syntax.ParenExpr:
		return ltExprKnownType(x.X, varTypes, structs)
	case *syntax.PathExpr:
		if x.Path != nil && len(x.Path.Segments) == 1 {
			return varTypes[x.Path.Segments[0].Name]
		}
	case *syntax.FieldExpr:
		bt := ltExprKnownType(x.X, varTypes, structs)
		if bt == nil {
			return nil
		}
		for {
			bt = unparenType(bt)
			if rt, ok := bt.(*syntax.RefType); ok {
				bt = rt.Elem
			} else {
				break
			}
		}
		if tt, ok := bt.(*syntax.TupleType); ok {
			if idx, err := strconv.Atoi(x.Name); err == nil && idx >= 0 && idx < len(tt.Elems) {
				return tt.Elems[idx]
			}
		}
		if sn := ltSimpleTypeName(bt); sn != "" {
			if st := structs[sn]; st != nil {
				for _, fld := range st.Fields {
					if fld.Name == x.Name {
						return fld.Type
					}
				}
			}
		}
	}
	return nil
}

func ltIsCellOfOption(t syntax.Type) bool {
	pt, ok := unparenType(t).(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	seg := pt.Path.Segments[len(pt.Path.Segments)-1]
	if seg.Name == "Cell" && seg.Args != nil && len(seg.Args.Args) >= 1 && seg.Args.Args[0].Type != nil {
		return ltSimpleTypeName(seg.Args.Args[0].Type) == "Option"
	}
	return false
}

func ltReturnsDynFnWithUnsizedRet(t syntax.Type) bool {
	t = unparenType(t)
	if rt, ok := t.(*syntax.RefType); ok {
		t = unparenType(rt.Elem)
	}
	dt, ok := t.(*syntax.DynTraitType)
	if !ok {
		return false
	}
	for _, b := range dt.Bounds {
		if b.Trait != nil && len(b.Trait.Segments) > 0 {
			seg := b.Trait.Segments[len(b.Trait.Segments)-1]
			if (seg.Name == "Fn" || seg.Name == "FnMut" || seg.Name == "FnOnce") && seg.Args != nil && seg.Args.Paren && seg.Args.Output != nil {
				if _, isDyn := unparenType(seg.Args.Output).(*syntax.DynTraitType); isDyn {
					return true
				}
				if _, isSlice := unparenType(seg.Args.Output).(*syntax.SliceType); isSlice {
					return true
				}
			}
		}
	}
	return false
}

func ltCallReturnOpaqueFn(e syntax.Expr, localFns map[string]*syntax.FnItem) string {
	ce, ok := e.(*syntax.CallExpr)
	if !ok {
		return ""
	}
	pe, ok := ce.Fn.(*syntax.PathExpr)
	if !ok || pe.Path == nil || len(pe.Path.Segments) != 1 {
		return ""
	}
	fnName := pe.Path.Segments[0].Name
	fdef := localFns[fnName]
	if fdef == nil || fdef.Sig.Ret == nil {
		return ""
	}
	hasImpl := false
	visitSyntax(fdef.Sig.Ret, func(n any) bool {
		if _, ok := n.(*syntax.ImplTraitType); ok {
			hasImpl = true
			return false
		}
		return true
	})
	if hasImpl {
		return fnName
	}
	return ""
}

func ltParamHasCyclicFnBound(fn *syntax.FnItem, paramName string) bool {
	mentionsDirectly := func(t syntax.Type) bool {
		found := false
		visitSyntax(t, func(n any) bool {
			if found {
				return false
			}
			if pt, ok := n.(*syntax.PathType); ok && pt.Path != nil {
				if pt.Path.QSelf != nil {
					// Skip `<F as Trait>::Assoc` projections (may normalize to concrete type).
					return false
				}
				if len(pt.Path.Segments) == 1 && pt.Path.Segments[0].Name == paramName {
					found = true
					return false
				}
			}
			return true
		})
		return found
	}
	checkBounds := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				seg := b.Trait.Segments[len(b.Trait.Segments)-1]
				if (seg.Name == "Fn" || seg.Name == "FnMut" || seg.Name == "FnOnce") && seg.Args != nil && seg.Args.Paren {
					for _, inp := range seg.Args.Inputs {
						if mentionsDirectly(inp) {
							return true
						}
					}
				}
			}
		}
		return false
	}
	for _, gp := range fn.Sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == paramName && checkBounds(gp.Bounds) {
			return true
		}
	}
	for _, wp := range fn.Sig.Generics.Where {
		if ltSimpleTypeName(wp.Type) == paramName && checkBounds(wp.Bounds) {
			return true
		}
	}
	return false
}

func ltIsStdMapReceiver(recv syntax.Expr, varTypes map[string]syntax.Type, structs map[string]*syntax.StructItem, selfName string) bool {
	switch r := recv.(type) {
	case *syntax.MethodCallExpr:
		switch r.Method {
		case "iter", "iter_mut", "into_iter", "chars", "bytes", "lines", "as_ref", "as_mut":
			return true
		}
	case *syntax.PathExpr:
		if r.Path != nil && len(r.Path.Segments) >= 1 {
			last := r.Path.Segments[len(r.Path.Segments)-1].Name
			if last == "None" {
				return true
			}
		}
	case *syntax.CallExpr:
		if pe, ok := r.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) >= 1 {
			last := pe.Path.Segments[len(pe.Path.Segments)-1].Name
			if last == "Some" || last == "Ok" || last == "Err" {
				return true
			}
		}
	case *syntax.FieldExpr:
		if pe, ok := r.X.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && pe.Path.Segments[0].Name == "self" && selfName != "" {
			if st := structs[selfName]; st != nil {
				for _, fld := range st.Fields {
					if fld.Name == r.Name {
						tn := ltSimpleTypeName(fld.Type)
						return tn == "Option" || tn == "Result"
					}
				}
			}
		}
	}
	if rt := ltExprKnownType(recv, varTypes, structs); rt != nil {
		tn := ltSimpleTypeName(rt)
		return tn == "Option" || tn == "Result"
	}
	return false
}

func ltParamRequiresFnOrFnMut(fn *syntax.FnItem, paramName string) bool {
	checkBounds := func(bounds []syntax.Bound) bool {
		for _, b := range bounds {
			if b.Trait != nil && len(b.Trait.Segments) > 0 {
				sn := b.Trait.Segments[len(b.Trait.Segments)-1].Name
				if sn == "Fn" || sn == "FnMut" {
					return true
				}
			}
		}
		return false
	}
	for _, gp := range fn.Sig.Generics.Params {
		if gp.Kind == syntax.TypeParam && gp.Name == paramName && checkBounds(gp.Bounds) {
			return true
		}
	}
	for _, wp := range fn.Sig.Generics.Where {
		if ltSimpleTypeName(wp.Type) == paramName && checkBounds(wp.Bounds) {
			return true
		}
	}
	return false
}

func ltExprIsNonCopyStringOrVec(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.MacroExpr:
		if x.Mac != nil && x.Mac.Path != nil && len(x.Mac.Path.Segments) > 0 {
			m := x.Mac.Path.Segments[len(x.Mac.Path.Segments)-1].Name
			return m == "format" || m == "vec"
		}
	case *syntax.CallExpr:
		if pe, ok := x.Fn.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 2 {
			h := pe.Path.Segments[0].Name
			return h == "String" || h == "Vec" || h == "Box"
		}
	}
	return false
}

func ltClosureMovesOutOf(cl *syntax.ClosureExpr, nonCopyArrays map[string]bool) bool {
	if len(nonCopyArrays) == 0 || cl.Body == nil {
		return false
	}
	moved := false
	visitSyntax(cl.Body, func(n any) bool {
		if moved {
			return false
		}
		if ls, ok := n.(*syntax.LetStmt); ok && ls.Init != nil {
			if pe, ok := ls.Init.(*syntax.PathExpr); ok && pe.Path != nil && len(pe.Path.Segments) == 1 && nonCopyArrays[pe.Path.Segments[0].Name] {
				if sp, ok := ls.Pat.(*syntax.SlicePat); ok {
					for _, el := range sp.Elems {
						if ip, ok := el.(*syntax.IdentPat); ok && ip.Name != "_" && !ip.ByRef {
							moved = true
							return false
						}
					}
				}
			}
		}
		return true
	})
	return moved
}

func ltIsDropHoldingMutRef(t syntax.Type, structs map[string]*syntax.StructItem, enums map[string]*syntax.EnumItem, dropTypes map[string]bool) bool {
	t = unparenType(t)
	if _, isRef := t.(*syntax.RefType); isRef {
		return false // borrowed param, not owned
	}
	pt, ok := t.(*syntax.PathType)
	if !ok || pt.Path == nil || len(pt.Path.Segments) == 0 {
		return false
	}
	seg := pt.Path.Segments[len(pt.Path.Segments)-1]
	// Unwrap Option<DropEnum<&mut T>>
	if seg.Name == "Option" && seg.Args != nil && len(seg.Args.Args) == 1 && seg.Args.Args[0].Type != nil {
		return ltIsDropHoldingMutRef(seg.Args.Args[0].Type, structs, enums, dropTypes)
	}
	if !dropTypes[seg.Name] {
		return false
	}
	// Check if type args contain `&mut` (e.g. `DropOption<&mut i32>`) OR if struct fields contain `&mut`.
	if seg.Args != nil {
		for _, ga := range seg.Args.Args {
			if ga.Type != nil {
				if rt, ok := unparenType(ga.Type).(*syntax.RefType); ok && rt.Mut {
					return true
				}
			}
		}
	}
	if st, ok := structs[seg.Name]; ok {
		for _, fld := range st.Fields {
			if rt, ok := unparenType(fld.Type).(*syntax.RefType); ok && rt.Mut {
				return true
			}
		}
	}
	return false
}

func ltTypeContainsRef(t syntax.Type) bool {
	found := false
	visitSyntax(t, func(n any) bool {
		if _, ok := n.(*syntax.RefType); ok {
			found = true
			return false
		}
		return true
	})
	return found
}
