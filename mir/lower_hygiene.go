package mir

import "github.com/TechDufus/go-rust/syntax"

// hygBind is one local binding in declaration order. Macro hygiene resolves
// an identifier written in a macro body against the bindings that existed
// where the macro was defined, which scope maps (latest binding wins) cannot
// express; this stack mirrors the interpreter's frame bindings.
type hygBind struct {
	name string
	mark uint32
	id   LocalID
}

func (fb *fnBuilder) hygPush() {
	fb.hygScope = append(fb.hygScope, len(fb.hyg))
}

func (fb *fnBuilder) hygPop() {
	if n := len(fb.hygScope); n > 0 {
		fb.hyg = fb.hyg[:fb.hygScope[n-1]]
		fb.hygScope = fb.hygScope[:n-1]
	}
}

// noteMacroDef records how many bindings are visible where the block-local
// macro_rules! item is defined.
func (fb *fnBuilder) noteMacroDef(it *syntax.MacroRulesItem) {
	if fb.macroDefN == nil {
		fb.macroDefN = map[*syntax.MacroRulesItem]int{}
	}
	fb.macroDefN[it] = len(fb.hyg)
}

// lookupHygienic finds `name` written with hygiene mark: a binding of the
// same mark, else (for a macro body's identifier) one visible at the macro's
// definition, written with the mark its tokens had there.
func (fb *fnBuilder) lookupHygienic(name string, mark uint32) (LocalID, bool) {
	for i := len(fb.hyg) - 1; i >= 0; i-- {
		if b := &fb.hyg[i]; b.name == name && b.mark == mark {
			return b.id, true
		}
	}
	lim := len(fb.hyg)
	for mark != 0 {
		if it := fb.l.cp.MarkMacroItem(mark); it != nil {
			if n, ok := fb.macroDefN[it]; ok && n < lim {
				lim = n
			}
		}
		mark = fb.l.cp.MarkParent(mark)
		for i := lim - 1; i >= 0; i-- {
			if b := &fb.hyg[i]; b.name == name && b.mark == mark {
				return b.id, true
			}
		}
	}
	return 0, false
}
