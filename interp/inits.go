package interp

import "github.com/TechDufus/go-rust/syntax"

// macroInits treats a macro call the checker cannot see into (`asm!`
// output operands, macros of other crates: `parenthesized!(x in input)`)
// as assigning every `let x;` local its tokens name: rustc sees the
// expansion, and a missed error beats a false E0381.
func (ck *checker) macroInits(m *syntax.MacroCall) {
	if m == nil {
		return
	}
	for _, t := range m.Tokens {
		if t.Kind != syntax.Ident {
			continue
		}
		for i := len(ck.vars) - 1; i >= 0; i-- {
			if v := &ck.vars[i]; v.name == t.Text && v.mark == t.Mark {
				if v.lateInit {
					v.uninit = false
				}
				break
			}
		}
	}
}

// unionInits returns the locals (by index) in any of the sets.
func unionInits(sets ...map[int]bool) map[int]bool {
	out := map[int]bool{}
	for _, s := range sets {
		for i := range s {
			out[i] = true
		}
	}
	return out
}

// intersectInits returns the locals in both a and b.
func intersectInits(a, b map[int]bool) map[int]bool {
	out := map[int]bool{}
	for i := range a {
		if b[i] {
			out[i] = true
		}
	}
	return out
}
