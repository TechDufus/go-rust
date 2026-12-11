package cgen

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/mir"
)

// HashMap / HashSet / BTreeMap / BTreeSet storage: an insertion-ordered array
// (`ptr`, `len`, `cap`) plus an open-addressing index (`buckets`, `bcap`,
// each bucket holding an array index + 1; 0 is empty). Lookups hash the key;
// removal swaps the last entry into the hole, so array order is not
// preserved. Ordered iteration (BTree semantics, and a deterministic order
// for HashMap) sorts a copy of the indices by key through <T>_order.
//
// A key type with a hand-written Hash / PartialEq / Ord is hashed, compared
// and ordered through the MIR functions gr_keyhash_* / gr_keyeq_* /
// gr_keycmp_* (mir/lower_keyfns.go); other keys use the structural versions
// emitted here.

// keyFn returns the name of the MIR key function prefix+<key>, forward
// declared, or "" when the program has none.
func (e *emitter) keyFn(prefix string, key *mir.Type) string {
	name := prefix + key.Mangle()
	fn := e.fnByName[name]
	if fn == nil {
		return ""
	}
	if k := "proto:" + name; !e.emittedHelp[k] {
		e.emittedHelp[k] = true
		fmt.Fprintf(&e.eqFwdDecls, "%s;\n", e.fnSignature(fn))
	}
	return name
}

func isScalarKey(k *mir.Type) bool {
	return k.IsNumeric() || k.Kind == mir.TyBool || k.Kind == mir.TyChar || k.Kind == mir.TyPtr || k.Kind == mir.TyFnPtr
}

// keyHashExpr is a C uint64 expression hashing the key variable `key`.
func (e *emitter) keyHashExpr(k *mir.Type) string {
	switch {
	case k.IsInt() || k.Kind == mir.TyBool || k.Kind == mir.TyChar:
		return "gr_hash_u64((uint64_t)key)"
	case k.Kind == mir.TyStr:
		return "gr_hash_bytes(key.ptr, key.len)"
	case k.Kind == mir.TyString:
		return "gr_hash_bytes(key.ptr, key.len)"
	}
	if fn := e.keyFn("gr_keyhash_", k); fn != "" {
		return fn + "(&key)"
	}
	return "0"
}

// keyEqExpr is a C bool expression comparing the key variables a and b.
func (e *emitter) keyEqExpr(k *mir.Type) string {
	if fn := e.keyFn("gr_keyeq_", k); fn != "" {
		return fn + "(&a, &b)"
	}
	if isScalarKey(k) {
		return "a == b"
	}
	return e.emitStructuralEqExpr(k, k, "a", "b")
}

// structCmpOK reports whether the structural order of t is meaningful: its
// ordering helpers can be generated and match the derived Ord.
func (e *emitter) structCmpOK(t *mir.Type, seen map[string]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case mir.TyUnit, mir.TyBool, mir.TyChar, mir.TyStr, mir.TyString:
		return true
	case mir.TyRef, mir.TyBox, mir.TyOption, mir.TyVec, mir.TySlice, mir.TyArray:
		return e.structCmpOK(t.Elem, seen)
	case mir.TyResult:
		return e.structCmpOK(t.Ok, seen) && e.structCmpOK(t.Err, seen)
	case mir.TyTuple:
		for _, el := range t.Elems {
			if !e.structCmpOK(el, seen) {
				return false
			}
		}
		return true
	case mir.TyStruct:
		if seen[t.Name] {
			return true
		}
		seen[t.Name] = true
		sd := e.structByKey[t.Name]
		if sd == nil {
			return false
		}
		for _, f := range sd.Fields {
			if !e.structCmpOK(f.Type, seen) {
				return false
			}
		}
		return true
	case mir.TyEnum:
		if seen[t.Name] {
			return true
		}
		seen[t.Name] = true
		en := e.enumByKey[t.Name]
		if en == nil {
			return false
		}
		for _, v := range en.Variants {
			for _, f := range v.Fields {
				if !e.structCmpOK(f.Type, seen) {
					return false
				}
			}
		}
		return true
	}
	return t.IsNumeric()
}

// keyCmpExpr is a C int expression ordering the key variables a and b
// (-1 / 0 / 1), or "" when the keys have no order to iterate in.
func (e *emitter) keyCmpExpr(k *mir.Type) string {
	if fn := e.keyFn("gr_keycmp_", k); fn != "" {
		return fn + "(&a, &b)"
	}
	if !e.structCmpOK(k, map[string]bool{}) {
		return ""
	}
	return e.emitStructuralCmpExpr(k, "a", "b")
}

func (e *emitter) emitHashMapHelpers(ht *mir.Type, cname, kC, vC string) {
	e.emitIndexedHelpers(cname, ht.Key, true, kC, vC, cname+"_kv")
}

func (e *emitter) emitHashSetHelpers(st *mir.Type, cname, elemC string) {
	e.emitIndexedHelpers(cname, st.Elem, false, elemC, "", elemC)
}

func (e *emitter) emitIndexedHelpers(cname string, key *mir.Type, isMap bool, kC, vC, entC string) {
	if e.emittedHelp[cname] {
		return
	}
	e.emittedHelp[cname] = true
	keyAt, keyStore, minCap := "m->ptr[i]", "m->ptr[m->len] = key;", "16"
	if isMap {
		keyAt, keyStore, minCap = "m->ptr[i].key", "m->ptr[m->len].key = key;", "8"
	}
	cmp := e.keyCmpExpr(key)
	haveCmp := cmp != ""
	if !haveCmp {
		cmp = "0"
	}
	r := strings.NewReplacer(
		"$KEYSTORE", keyStore, "$KEYAT", keyAt, "$MINCAP", minCap,
		"$HASH", e.keyHashExpr(key), "$HAVECMP", fmt.Sprint(boolInt(haveCmp)),
		"$EQ", e.keyEqExpr(key), "$CMP", cmp,
		"$T", cname, "$K", kC, "$E", entC, "$V", vC,
	)
	h := &e.helperDecls
	h.WriteString(r.Replace(`static inline $T $T_new(void) { $T m = { NULL, 0, 0, NULL, 0 }; return m; }
static inline $K *$T_keyat(const $T *m, size_t i) { return &($KEYAT); }
static inline uint64_t $T_hash($K key) { return $HASH; }
static inline bool $T_keyeq($K a, $K b) { return $EQ; }
static inline int $T_cmp($K a, $K b) { return $CMP; }
static inline void $T_rehash($T *m, size_t nbc) {
    size_t *nb = (size_t *)calloc(nbc, sizeof(size_t));
    if (!nb) gr_panic("oom");
    size_t mask = nbc - 1;
    for (size_t i = 0; i < m->len; i++) {
        size_t pos = (size_t)$T_hash(*$T_keyat(m, i)) & mask;
        while (nb[pos] != 0) pos = (pos + 1) & mask;
        nb[pos] = i + 1;
    }
    free(m->buckets);
    m->buckets = nb;
    m->bcap = nbc;
}
static inline size_t $T_slot(const $T *m, $K key) {
    if (m->len == 0) return SIZE_MAX;
    size_t mask = m->bcap - 1;
    size_t pos = (size_t)$T_hash(key) & mask;
    while (m->buckets[pos] != 0) {
        size_t idx = m->buckets[pos] - 1;
        if ($T_keyeq(*$T_keyat(m, idx), key)) return idx;
        pos = (pos + 1) & mask;
    }
    return SIZE_MAX;
}
static inline size_t $T_add($T *m, $K key) {
    if (m->bcap == 0 || (m->len + 1) * 10 >= m->bcap * 7) $T_rehash(m, m->bcap ? m->bcap * 2 : 32);
    if (m->len >= m->cap) {
        size_t nc = m->cap ? m->cap * 2 : $MINCAP;
        m->ptr = ($E *)realloc(m->ptr, nc * sizeof($E));
        if (!m->ptr) gr_panic("oom");
        m->cap = nc;
    }
    memset(&m->ptr[m->len], 0, sizeof($E));
    $KEYSTORE
    size_t mask = m->bcap - 1;
    size_t pos = (size_t)$T_hash(key) & mask;
    while (m->buckets[pos] != 0) pos = (pos + 1) & mask;
    m->buckets[pos] = m->len + 1;
    return m->len++;
}
static inline void $T_unlink($T *m, size_t idx) {
    size_t mask = m->bcap - 1;
    size_t pos = (size_t)$T_hash(*$T_keyat(m, idx)) & mask;
    while (m->buckets[pos] != idx + 1) pos = (pos + 1) & mask;
    size_t i = pos;
    for (;;) {
        size_t j = i;
        for (;;) {
            j = (j + 1) & mask;
            if (m->buckets[j] == 0) { m->buckets[i] = 0; goto done; }
            size_t k = (size_t)$T_hash(*$T_keyat(m, m->buckets[j] - 1)) & mask;
            if (i <= j ? (i < k && k <= j) : (i < k || k <= j)) continue;
            break;
        }
        m->buckets[i] = m->buckets[j];
        i = j;
    }
done:;
    size_t last = m->len - 1;
    if (idx != last) {
        size_t p = (size_t)$T_hash(*$T_keyat(m, last)) & mask;
        while (m->buckets[p] != last + 1) p = (p + 1) & mask;
        m->buckets[p] = idx + 1;
        m->ptr[idx] = m->ptr[last];
    }
    m->len--;
}
static inline size_t *$T_order(const $T *m) {
    size_t n = m->len;
    size_t *a = (size_t *)malloc((n ? n : 1) * sizeof(size_t));
    for (size_t i = 0; i < n; i++) a[i] = i;
    if ($HAVECMP && n > 1) {
        size_t *b = (size_t *)malloc(n * sizeof(size_t));
        for (size_t w = 1; w < n; w *= 2) {
            for (size_t lo = 0; lo < n; lo += 2 * w) {
                size_t mid = lo + w < n ? lo + w : n, hi = lo + 2 * w < n ? lo + 2 * w : n;
                size_t i = lo, j = mid, k = lo;
                while (i < mid && j < hi) {
                    if ($T_cmp(*$T_keyat(m, a[j]), *$T_keyat(m, a[i])) == -1) b[k++] = a[j++]; else b[k++] = a[i++];
                }
                while (i < mid) b[k++] = a[i++];
                while (j < hi) b[k++] = a[j++];
            }
            size_t *t = a; a = b; b = t;
        }
        free(b);
    }
    return a;
}
static inline size_t $T_edge(const $T *m, bool want_max) {
    if (m->len == 0) return SIZE_MAX;
    size_t best = 0;
    for (size_t i = 1; i < m->len; i++) {
        int c = $T_cmp(*$T_keyat(m, i), *$T_keyat(m, best));
        if (want_max ? c == 1 : c == -1) best = i;
    }
    return best;
}
`))
	if isMap {
		h.WriteString(r.Replace(`static inline $V *$T_get_or_insert_zero($T *m, $K key) {
    size_t i = $T_slot(m, key);
    if (i == SIZE_MAX) i = $T_add(m, key);
    return &m->ptr[i].val;
}
static inline $V *$T_find(const $T *m, $K key) {
    size_t i = $T_slot(m, key);
    return i == SIZE_MAX ? NULL : &m->ptr[i].val;
}
static inline $V *$T_index(const $T *m, $K key) {
    $V *p = $T_find(m, key);
    if (!p) gr_panic("no entry found for key");
    return p;
}
static inline bool $T_remove($T *m, $K key, $V *out) {
    size_t i = $T_slot(m, key);
    if (i == SIZE_MAX) return false;
    *out = m->ptr[i].val;
    $T_unlink(m, i);
    return true;
}
`))
		return
	}
	h.WriteString(r.Replace(`static inline bool $T_contains(const $T *s, $K val) { return $T_slot(s, val) != SIZE_MAX; }
static inline bool $T_insert($T *s, $K val) {
    if ($T_slot(s, val) != SIZE_MAX) return false;
    $T_add(s, val);
    return true;
}
static inline bool $T_remove($T *s, $K val) {
    size_t i = $T_slot(s, val);
    if (i == SIZE_MAX) return false;
    $T_unlink(s, i);
    return true;
}
`))
}
