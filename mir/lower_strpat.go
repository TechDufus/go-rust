package mir

import "github.com/TechDufus/go-rust/syntax"

// str methods whose pattern argument is a predicate (closure or fn path such
// as `char::is_whitespace`) or a set of chars (`&['x', 'y'][..]`, `['x', 'y']`)
// rather than a str / char. They scan `chars()` with the predicate or set,
// via templates, so the pattern is evaluated exactly as in source.

// isStrPredArg reports whether arg is syntactically a predicate pattern.
func isStrPredArg(arg syntax.Expr) bool {
	switch pa := unwrapParens(arg).(type) {
	case *syntax.ClosureExpr:
		return true
	case *syntax.PathExpr:
		return pa.Path != nil && len(pa.Path.Segments) >= 2
	}
	return false
}

// isCharSetType reports whether t is (a reference to) a slice, array or Vec
// of char.
func isCharSetType(t *Type) bool {
	for t != nil && t.Kind == TyRef {
		t = t.Elem
	}
	if t == nil {
		return false
	}
	switch t.Kind {
	case TySlice, TyArray, TyVec:
		return t.Elem != nil && t.Elem.Kind == TyChar
	}
	return false
}

// lowerStrPatTemplate lowers `s.contains(p)`, `s.replace(p, to)` or
// `s.replacen(p, to, n)` for a predicate / char-set pattern p. pat is the
// lowered pattern operand for a char set (zero Operand for a predicate, whose
// expression is spliced from e.Args[0]).
func (fb *fnBuilder) lowerStrPatTemplate(s Operand, e *syntax.MethodCallExpr, pat Operand, isPred bool) Operand {
	binds := []tmplBind{{"__s", fb.coerce(s, StrTy)}}
	var exprs map[string]syntax.Expr
	test := "__p.contains(&__c)"
	head := ""
	if isPred {
		exprs = map[string]syntax.Expr{"__p": e.Args[0]}
		head = "let __p = (); "
		test = "__p(__c)"
	} else {
		binds = append(binds, tmplBind{"__p", pat})
	}
	switch e.Method {
	case "contains":
		src := "{ " + head + "let mut __r = false; for __c in __s.chars() { if " + test + " { __r = true; break; } } __r }"
		return fb.lowerTemplate(src, binds, exprs, BoolTy, e.Pos)
	case "replace":
		to := fb.coerce(fb.lowerExpr(e.Args[1], StrTy), StrTy)
		binds = append(binds, tmplBind{"__to", to})
		src := "{ " + head + "let mut __o = String::new(); for __c in __s.chars() { if " + test + " { __o.push_str(__to); } else { __o.push(__c); } } __o }"
		return fb.lowerTemplate(src, binds, exprs, StringTy, e.Pos)
	default: // replacen
		to := fb.coerce(fb.lowerExpr(e.Args[1], StrTy), StrTy)
		n := fb.coerce(fb.lowerExpr(e.Args[2], UsizeTy), UsizeTy)
		binds = append(binds, tmplBind{"__to", to}, tmplBind{"__n", n})
		src := "{ " + head + "let mut __o = String::new(); let mut __k = 0usize; for __c in __s.chars() { if __k < __n && " + test + " { __o.push_str(__to); __k += 1; } else { __o.push(__c); } } __o }"
		return fb.lowerTemplate(src, binds, exprs, StringTy, e.Pos)
	}
}
