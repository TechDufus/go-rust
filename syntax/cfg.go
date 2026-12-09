package syntax

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Conditional compilation for the fixed target gorust emulates
// (x86_64-unknown-linux-gnu, debug build), extended with user --cfg flags.

// CfgFlags holds user-supplied --cfg predicates: bare keys (`--cfg foo`) and
// key-value pairs (`--cfg feature="std"`).
type CfgFlags struct {
	Keys   map[string]bool
	Values map[string][]string
	// Release is an optimized profile (`cargo --release`, `-O`): rustc then
	// turns debug_assertions and overflow_checks off.
	Release bool
}

// ReleaseCfgSpec is the internal --cfg specification selecting the release
// profile (not a valid user cfg key).
const ReleaseCfgSpec = "-debug-assertions"

// HasKey reports whether bare key k was enabled via `--cfg <k>`.
func (f CfgFlags) HasKey(k string) bool {
	return f.Keys[k]
}

// HasValue reports whether key-value pair k=v was enabled via `--cfg <k>="<v>"`.
func (f CfgFlags) HasValue(k, v string) bool {
	return slices.Contains(f.Values[k], v)
}

// ParseCfgSpecs parses a list of `--cfg` specifications (e.g. `foo`,
// `feature="std"`, `key=val`) into CfgFlags.
func ParseCfgSpecs(specs []string) (CfgFlags, error) {
	var f CfgFlags
	for _, raw := range specs {
		spec := strings.TrimSpace(raw)
		if spec == ReleaseCfgSpec {
			f.Release = true
			continue
		}
		if spec == "" {
			return CfgFlags{}, fmt.Errorf("empty --cfg specification")
		}
		key, val, hasEq := strings.Cut(spec, "=")
		key = strings.TrimSpace(key)
		if !validCfgKey(key) {
			return CfgFlags{}, fmt.Errorf("invalid cfg key %q", key)
		}
		if !hasEq {
			if f.Keys == nil {
				f.Keys = map[string]bool{}
			}
			f.Keys[key] = true
			continue
		}
		val = strings.TrimSpace(val)
		if strings.HasPrefix(val, "\"") {
			if len(val) < 2 || !strings.HasSuffix(val, "\"") {
				return CfgFlags{}, fmt.Errorf("unterminated string in cfg value %q", val)
			}
			if uq, err := strconv.Unquote(val); err == nil {
				val = uq
			} else {
				val = val[1 : len(val)-1]
			}
		}
		if f.Values == nil {
			f.Values = map[string][]string{}
		}
		if !slices.Contains(f.Values[key], val) {
			f.Values[key] = append(f.Values[key], val)
		}
	}
	return f, nil
}

func validCfgKey(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if r != '_' && !unicode.IsLetter(r) {
				return false
			}
		} else if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// activeCfg holds the user --cfg flags active during the current parse/check/run
// (serialized by interp's runMu).
var activeCfg CfgFlags

// SetCfgFlags installs flags as the active cfg set for CfgTrue, EvalCfg, and
// #[cfg_attr(...)] expansion, returning a function that restores the previous set.
func SetCfgFlags(flags CfgFlags) func() {
	prev := activeCfg
	activeCfg = flags
	return func() { activeCfg = prev }
}

// CfgTrue reports whether every #[cfg(...)] attribute in attrs holds.
func CfgTrue(attrs []Attr) bool {
	return CfgTrueWith(attrs, activeCfg)
}

// CfgTrueWith reports whether every #[cfg(...)] attribute in attrs holds under flags.
func CfgTrueWith(attrs []Attr, flags CfgFlags) bool {
	for _, a := range attrs {
		if a.Path == "cfg" && !EvalCfgWith(unwrapParens(a.Tokens), flags) {
			return false
		}
	}
	return true
}

// EvalCfg evaluates a cfg predicate under the active cfg flags.
func EvalCfg(toks []Token) bool {
	return EvalCfgWith(toks, activeCfg)
}

// EvalCfgWith evaluates a cfg predicate under flags.
func EvalCfgWith(toks []Token, flags CfgFlags) bool {
	v, _ := evalCfg(flattenInterp(toks), flags)
	return v
}

// flattenInterp replaces interpolated macro fragments (`#[cfg($e)]`) by
// their original tokens.
func flattenInterp(toks []Token) []Token {
	has := false
	for _, t := range toks {
		if t.Kind == Interp {
			has = true
			break
		}
	}
	if !has {
		return toks
	}
	var out []Token
	for _, t := range toks {
		if t.Kind == Interp {
			out = append(out, flattenInterp(t.Orig)...)
			continue
		}
		out = append(out, t)
	}
	return out
}

func unwrapParens(toks []Token) []Token {
	if len(toks) >= 2 && toks[0].Is("(") && toks[len(toks)-1].Is(")") {
		return toks[1 : len(toks)-1]
	}
	return toks
}

// splitTopLevel splits tokens on commas outside delimiters.
func splitTopLevel(toks []Token) [][]Token {
	var args [][]Token
	start, d := 0, 0
	for j, t := range toks {
		switch {
		case t.Is("(") || t.Is("[") || t.Is("{"):
			d++
		case t.Is(")") || t.Is("]") || t.Is("}"):
			d--
		case t.Is(",") && d == 0:
			args = append(args, toks[start:j])
			start = j + 1
		}
	}
	if start < len(toks) {
		args = append(args, toks[start:])
	}
	return args
}

func evalCfg(toks []Token, flags CfgFlags) (bool, int) {
	if len(toks) == 0 {
		return true, 0
	}
	name := toks[0].Text
	i := 1
	if i < len(toks) && toks[i].Is("(") {
		depth := 0
		end := i
		for j := i; j < len(toks); j++ {
			if toks[j].Is("(") {
				depth++
			} else if toks[j].Is(")") {
				depth--
				if depth == 0 {
					end = j
					break
				}
			}
		}
		args := splitTopLevel(toks[i+1 : end])
		switch name {
		case "all":
			for _, a := range args {
				if v, _ := evalCfg(a, flags); !v {
					return false, end + 1
				}
			}
			return true, end + 1
		case "any":
			for _, a := range args {
				if v, _ := evalCfg(a, flags); v {
					return true, end + 1
				}
			}
			return false, end + 1
		case "not":
			if len(args) == 1 {
				v, _ := evalCfg(args[0], flags)
				return !v, end + 1
			}
		}
		return false, end + 1
	}
	if i+1 < len(toks) && toks[i].Is("=") {
		val := toks[i+1].Val
		if toks[i+1].Kind == Str && flags.HasValue(name, val) {
			return true, i + 2
		}
		switch name {
		case "target_os":
			return val == "linux", i + 2
		case "target_family":
			return val == "unix", i + 2
		case "target_pointer_width":
			return val == "64", i + 2
		case "target_arch":
			return val == "x86_64", i + 2
		case "target_endian":
			return val == "little", i + 2
		case "panic":
			return val == "unwind", i + 2
		case "target_env":
			return val == "gnu", i + 2
		case "target_vendor":
			return val == "unknown", i + 2
		case "target_has_atomic", "target_has_atomic_primitive_alignment":
			return val == "8" || val == "16" || val == "32" || val == "64" || val == "ptr", i + 2
		case "target_feature":
			// rustc's x86_64 baseline enables fxsr, sse and sse2, but code
			// gated on them uses core::arch SIMD intrinsics gorust does not
			// provide: the portable paths are checked instead.
			return false, i + 2
		case "target_abi":
			return val == "", i + 2
		}
		return false, i + 2
	}
	switch name {
	case "true", "unix", "target_has_atomic":
		return true, 1
	case "debug_assertions", "overflow_checks":
		return !flags.Release, 1
	case "false":
		return false, 1
	}
	if flags.HasKey(name) {
		return true, 1
	}
	return false, 1
}

// expandCfgAttr replaces #[cfg_attr(pred, a, b)] with a and b when pred
// holds (and drops it otherwise). A cfg_attr that is not a non-empty list
// is kept as written, for the checker to report.
func expandCfgAttr(a Attr) []Attr {
	if len(a.Tokens) < 3 || !a.Tokens[0].Is("(") || !a.Tokens[len(a.Tokens)-1].Is(")") {
		return []Attr{a}
	}
	args := splitTopLevel(flattenInterp(unwrapParens(a.Tokens)))
	if len(args) == 0 || !EvalCfg(args[0]) {
		return nil
	}
	var out []Attr
	for _, at := range args[1:] {
		na := Attr{Pos: a.Pos, Inner: a.Inner}
		if len(at) > 0 {
			na.NamePos = at[0].Pos
		}
		setAttrPath(&na, at)
		if na.Path == "cfg_attr" {
			out = append(out, expandCfgAttr(na)...)
			continue
		}
		out = append(out, na)
	}
	return out
}
