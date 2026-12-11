package mir

import (
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// stdTypeDef finds a type declared by the prelude at std::<mod>::<name>
// (an empty mod names the std root).
func (l *lowerer) stdTypeDef(mod, name string) *interp.TypeDef {
	m := l.cp.Std.Root
	if mod != "" {
		sm, ok := m.Types[mod].(*interp.Module)
		if !ok {
			return nil
		}
		m = sm
	}
	td, _ := m.Types[name].(*interp.TypeDef)
	return td
}

// stdSrcType resolves a type written in source form (`Box<dyn std::any::Any
// + Send>`) against the current module.
func (fb *fnBuilder) stdSrcType(src string) *Type {
	toks, err := syntax.Lex("<template>", src, syntax.Edition2021)
	if err != nil {
		panic("mir: stdSrcType: " + err.Error() + ": " + src)
	}
	ty, err := syntax.NewParser("<template>", toks).ParseTypeAll()
	if err != nil {
		panic("mir: stdSrcType: " + err.Error() + ": " + src)
	}
	return fb.l.resolveType(ty, fb.mod, fb.selfTy, fb.tyArgs)
}

// poisonErrTy is `PoisonError<guard>`, the error of a poisoned lock.
func (fb *fnBuilder) poisonErrTy(guard *Type) *Type {
	if td := fb.l.stdTypeDef("sync", "PoisonError"); td != nil {
		return fb.l.instantiateTypeDef(td, []*Type{guard})
	}
	return StringTy
}
