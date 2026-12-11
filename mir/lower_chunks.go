package mir

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// turboConstN reads the const generic `N` of `slice.method::<N>()`.
func (fb *fnBuilder) turboConstN(e *syntax.MethodCallExpr, want *Type) int64 {
	if e.Turbo != nil {
		for _, a := range e.Turbo.Args {
			if a.Const != nil {
				if cv, ok := fb.l.evalConstInt(a.Const, fb.mod, fb.selfTy, fb.tyArgs); ok {
					return cv
				}
			}
		}
	}
	return -1
}

// lowerChunkMethod lowers the const-generic slice chunk splitters:
// split_first_chunk / split_last_chunk (and _mut) via templates over
// first_chunk / last_chunk, and as_chunks / as_rchunks (the slice reinterpreted
// as `[[T; N]]` plus the remainder) via the slice_as_chunks intrinsic.
func (fb *fnBuilder) lowerChunkMethod(base Place, bty *Type, e *syntax.MethodCallExpr, want *Type) (Operand, bool) {
	if (bty.Kind != TySlice && bty.Kind != TyVec && bty.Kind != TyArray) || len(e.Args) != 0 {
		return Operand{}, false
	}
	n := fb.turboConstN(e, want)
	if n < 0 {
		return Operand{}, false
	}
	switch e.Method {
	case "split_first_chunk", "split_first_chunk_mut", "split_last_chunk", "split_last_chunk_mut":
		isMut := strings.HasSuffix(e.Method, "_mut")
		ref, sfx := "&", ""
		if isMut {
			ref, sfx = "&mut ", "_mut"
		}
		var src string
		if strings.HasPrefix(e.Method, "split_first") {
			src = fmt.Sprintf("{ if __v.len() >= %[1]d { Some((__v.first_chunk%[3]s::<%[1]d>().unwrap(), %[2]s__v[%[1]d..])) } else { None } }", n, ref, sfx)
		} else {
			src = fmt.Sprintf("{ let __l = __v.len(); if __l >= %[1]d { Some((%[2]s__v[..__l - %[1]d], __v.last_chunk%[3]s::<%[1]d>().unwrap())) } else { None } }", n, ref, sfx)
		}
		return fb.lowerTemplate(src, []tmplBind{{"__v", fb.placeAsSlice(base, isMut)}}, nil, nil, e.Pos), true
	case "as_chunks", "as_rchunks", "as_chunks_mut", "as_rchunks_mut":
		if n == 0 {
			return Operand{}, false
		}
		isMut := strings.HasSuffix(e.Method, "_mut")
		slOp := fb.placeAsSlice(base, isMut)
		chunks := &Type{Kind: TySlice, Elem: &Type{Kind: TyArray, Elem: bty.Elem, Len: n}, Mut: isMut}
		rem := &Type{Kind: TySlice, Elem: bty.Elem, Mut: isMut}
		tt := &Type{Kind: TyTuple, Elems: []*Type{chunks, rem}}
		if strings.HasPrefix(e.Method, "as_rchunks") {
			tt = &Type{Kind: TyTuple, Elems: []*Type{rem, chunks}}
		}
		tmp := fb.newTemp(tt)
		op := "front"
		if strings.HasPrefix(e.Method, "as_rchunks") {
			op = "back"
		}
		fb.emitAssign(tmp, Rvalue{Kind: RvIntrinsic, Intrinsic: "slice_as_chunks", Op: op, Elems: []Operand{slOp, fb.intOp(n, UsizeTy)}, Type: tt})
		return Operand{Kind: OpCopy, Place: tmp}, true
	}
	return Operand{}, false
}
