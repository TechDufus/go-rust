package syntax

// Conditional compilation for the fixed target gorust emulates
// (x86_64-unknown-linux-gnu, debug build).

// CfgTrue reports whether every #[cfg(...)] attribute in attrs holds.
func CfgTrue(attrs []Attr) bool {
	for _, a := range attrs {
		if a.Path == "cfg" && !EvalCfg(unwrapParens(a.Tokens)) {
			return false
		}
	}
	return true
}

// EvalCfg evaluates a cfg predicate.
func EvalCfg(toks []Token) bool {
	v, _ := evalCfg(flattenInterp(toks))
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

func evalCfg(toks []Token) (bool, int) {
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
				if v, _ := evalCfg(a); !v {
					return false, end + 1
				}
			}
			return true, end + 1
		case "any":
			for _, a := range args {
				if v, _ := evalCfg(a); v {
					return true, end + 1
				}
			}
			return false, end + 1
		case "not":
			if len(args) == 1 {
				v, _ := evalCfg(args[0])
				return !v, end + 1
			}
		}
		return false, end + 1
	}
	if i+1 < len(toks) && toks[i].Is("=") {
		val := toks[i+1].Val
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
	case "true", "unix", "debug_assertions", "target_has_atomic", "overflow_checks":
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
		i := 0
		path := ""
		for i < len(at) && at[i].Kind == Ident {
			if path != "" {
				path += "::"
			}
			path += at[i].Text
			i++
			if i < len(at) && at[i].Is("::") {
				i++
				continue
			}
			break
		}
		na.Path = path
		na.Tokens = at[i:]
		if na.Path == "cfg_attr" {
			out = append(out, expandCfgAttr(na)...)
			continue
		}
		out = append(out, na)
	}
	return out
}
