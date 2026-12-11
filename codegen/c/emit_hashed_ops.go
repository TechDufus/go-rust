package cgen

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/mir"
)

// Intrinsics over the indexed hash storage (emit_hashed.go) behind BTreeMap /
// BTreeSet's ordered API and the retain / drain family. The first operand is
// the map or set by reference.
//
//	hashmap_edge / hashset_edge          AggName "first" | "last": Option<(&K, &V)> / Option<&T>
//	hashmap_pop_edge / hashset_pop_edge  the same, removed and owned
//	hashmap_get_entry / hashset_get      (&map, key): the stored key with its value / by itself
//	hashmap_remove_entry / hashset_take  (&mut map, key): the removed entry, owned
//	hashmap_extract / hashset_extract    (&mut map, &Vec<bool>): removes the entries whose
//	                                     mask flag (by rank in key order) is set, returning
//	                                     them in key order as a Vec
func (e *emitter) emitHashedIntrinsic(out *strings.Builder, fn *mir.Function, rv mir.Rvalue, dst string) (bool, error) {
	switch rv.Intrinsic {
	case "hashmap_edge", "hashmap_pop_edge", "hashset_edge", "hashset_pop_edge":
	case "hashmap_get_entry", "hashmap_remove_entry", "hashset_get", "hashset_take":
	case "hashmap_extract", "hashset_extract":
	default:
		return false, nil
	}
	isMap := strings.HasPrefix(rv.Intrinsic, "hashmap_")
	ct := rv.Elems[0].Type().Elem
	cn := e.cType(ct)
	m := e.nextTmp()
	i := e.nextTmp()
	fmt.Fprintf(out, "    { %s *%s = %s; size_t %s;", cn, m, e.emitOp(fn, rv.Elems[0]), i)
	// entry/val name the stored key and value (maps) or the element (sets).
	key, val := fmt.Sprintf("%s->ptr[%s].key", m, i), fmt.Sprintf("%s->ptr[%s].val", m, i)
	if !isMap {
		key = fmt.Sprintf("%s->ptr[%s]", m, i)
	}
	// ref / owned give the C initializer of the result payload.
	ref := "&" + key
	owned := key
	if isMap {
		ref = fmt.Sprintf("{ &%s, &%s }", key, val)
		owned = fmt.Sprintf("{ %s, %s }", key, val)
	}
	setSome := func(payload string) string {
		if isMap {
			return fmt.Sprintf("(%s).is_some = true; { %s _p = %s; (%s).val = _p; }", dst, e.cType(rv.Type.Elem), payload, dst)
		}
		return fmt.Sprintf("(%s).is_some = true; (%s).val = %s;", dst, dst, payload)
	}
	none := fmt.Sprintf("(%s).is_some = false;", dst)
	switch rv.Intrinsic {
	case "hashmap_edge", "hashset_edge":
		fmt.Fprintf(out, " %s = %s_edge(%s, %v); if (%s == SIZE_MAX) { %s } else { %s }", i, cn, m, rv.AggName == "last", i, none, setSome(ref))
	case "hashmap_pop_edge", "hashset_pop_edge":
		fmt.Fprintf(out, " %s = %s_edge(%s, %v); if (%s == SIZE_MAX) { %s } else { %s %s_unlink(%s, %s); }", i, cn, m, rv.AggName == "last", i, none, setSome(owned), cn, m, i)
	case "hashmap_get_entry", "hashset_get":
		fmt.Fprintf(out, " %s = %s_slot(%s, %s); if (%s == SIZE_MAX) { %s } else { %s }", i, cn, m, e.emitOp(fn, rv.Elems[1]), i, none, setSome(ref))
	case "hashmap_remove_entry", "hashset_take":
		fmt.Fprintf(out, " %s = %s_slot(%s, %s); if (%s == SIZE_MAX) { %s } else { %s %s_unlink(%s, %s); }", i, cn, m, e.emitOp(fn, rv.Elems[1]), i, none, setSome(owned), cn, m, i)
	case "hashmap_extract", "hashset_extract":
		vname := e.cType(rv.Type)
		pick := "true"
		if len(rv.Elems) > 1 {
			pick = fmt.Sprintf("(%s)->ptr[_r]", e.emitOp(fn, rv.Elems[1]))
		}
		entry := fmt.Sprintf("%s->ptr[_k]", m)
		item := entry
		if isMap {
			item = fmt.Sprintf("(%s){ %s.key, %s.val }", e.cType(rv.Type.Elem), entry, entry)
		}
		fmt.Fprintf(out, " size_t _n = %s->len; size_t *_ord = %s_order(%s); bool *_rm = (bool *)calloc(_n ? _n : 1, 1); %s = %s_new();", m, cn, m, dst, vname)
		fmt.Fprintf(out, " for (size_t _r = 0; _r < _n; _r++) { if (%s) { size_t _k = _ord[_r]; _rm[_k] = true; %s_push(&%s, %s); } }", pick, vname, dst, item)
		fmt.Fprintf(out, " size_t _j = 0; for (size_t _k = 0; _k < _n; _k++) { if (!_rm[_k]) %s->ptr[_j++] = %s->ptr[_k]; } %s->len = _j; if (%s->bcap) %s_rehash(%s, %s->bcap); free(_ord); free(_rm);", m, m, m, m, cn, m, m)
	}
	out.WriteString(" }\n")
	return true, nil
}
