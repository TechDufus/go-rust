package mir

import (
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// seqElemRefDepth returns the element type of a Vec / slice / array type t
// with its leading reference levels stripped, and how many were stripped.
func seqElemRefDepth(t *Type) (*Type, int, bool) {
	if t == nil || (t.Kind != TyVec && t.Kind != TySlice && t.Kind != TyArray) || t.Elem == nil {
		return nil, 0, false
	}
	el, depth := t.Elem, 0
	for el.Kind == TyRef && el.Elem != nil {
		el = el.Elem
		depth++
	}
	return el, depth, true
}

// lowerSeqEqMixedRef lowers `a.iter().eq(b.iter().rev())` style comparisons
// where one side is held as a slice of T (a plain `.iter()` view) and the
// other as a Vec of &T (a materialized adapter): the element tests dereference
// each side to the same level. aRef / bRef are references to the operands.
func (fb *fnBuilder) lowerSeqEqMixedRef(aRef, bRef Place, e *syntax.MethodCallExpr) (Operand, bool) {
	if e.Method != "eq" && e.Method != "ne" {
		return Operand{}, false
	}
	at, bt := aRef.Type, bRef.Type
	if at == nil || bt == nil || at.Kind != TyRef || bt.Kind != TyRef {
		return Operand{}, false
	}
	ae, ad, ok1 := seqElemRefDepth(at.Elem)
	be, bd, ok2 := seqElemRefDepth(bt.Elem)
	if !ok1 || !ok2 || ad == bd || !TypeEq(ae, be) {
		return Operand{}, false
	}
	test := strings.Repeat("*", ad) + "__a[__i] == " + strings.Repeat("*", bd) + "__b[__i]"
	src := "{ let __n = __a.len(); let mut __r = __n == __b.len(); let mut __i = 0usize; while __r && __i < __n { if !(" + test + ") { __r = false; } __i += 1; } "
	if e.Method == "ne" {
		src += "!__r }"
	} else {
		src += "__r }"
	}
	return fb.lowerTemplate(src, []tmplBind{
		{"__a", Operand{Kind: OpCopy, Place: aRef}},
		{"__b", Operand{Kind: OpCopy, Place: bRef}},
	}, nil, BoolTy, e.Pos), true
}
