package cgen

import (
	"fmt"

	"github.com/TechDufus/go-rust/mir"
	"github.com/TechDufus/go-rust/syntax"
)

// fmtSpecSetRestore returns the C statements that make spec the current
// Formatter spec (gr_dbg_spec) while one format argument renders, and restore
// the previous one afterwards. Primitive arguments with a default spec never
// read it, so they get nothing. (FmtSpec.Width is -1 / 0 when absent.)
func (e *emitter) fmtSpecSetRestore(fn *mir.Function, arg mir.Operand, spec syntax.FmtSpec, elems []mir.Operand) (string, string) {
	ty := arg.Type()
	for ty != nil && (ty.Kind == mir.TyRef || ty.Kind == mir.TyMutexGuard || ty.Kind == mir.TyRwGuard) {
		ty = ty.Elem
	}
	nonDefault := spec.Width > 0 || spec.WidthArg >= 0 || spec.Prec >= 0 || spec.PrecArg >= 0 ||
		spec.Fill != 0 || spec.Align != 0 || spec.Sign != 0 || spec.Zero
	if !nonDefault && ty != nil {
		switch ty.Kind {
		case mir.TyBool, mir.TyChar, mir.TyStr, mir.TyString, mir.TyUnit,
			mir.TyI8, mir.TyI16, mir.TyI32, mir.TyI64, mir.TyIsize, mir.TyI128,
			mir.TyU8, mir.TyU16, mir.TyU32, mir.TyU64, mir.TyUsize, mir.TyU128,
			mir.TyF32, mir.TyF64:
			return "", ""
		}
	}
	width, prec := fmt.Sprint(spec.Width), fmt.Sprint(spec.Prec)
	hasW, hasP := spec.Width > 0, spec.Prec >= 0
	if spec.WidthArg >= 0 && spec.WidthArg < len(elems) {
		width = "(int)(" + e.derefFmtArg(fn, elems[spec.WidthArg]) + ")"
		hasW = true
	}
	if spec.PrecArg >= 0 && spec.PrecArg < len(elems) {
		prec = "(int)(" + e.derefFmtArg(fn, elems[spec.PrecArg]) + ")"
		hasP = true
	}
	if !hasW {
		width = "0"
	}
	if !hasP {
		prec = "0"
	}
	set := fmt.Sprintf(" gr_spec _sp_sv = gr_dbg_spec; gr_dbg_spec = (gr_spec){ %d, %s, %d, %s, %d, %d, %d, %d, %d };",
		boolInt(hasW), width, boolInt(hasP), prec, spec.Fill, int(spec.Align), boolInt(spec.Sign == '+'), boolInt(spec.Sign == '-'), boolInt(spec.Zero))
	return set, " gr_dbg_spec = _sp_sv;"
}
