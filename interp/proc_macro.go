package interp

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/TechDufus/go-rust/syntax"
)

// ProcMacroSpec describes a compiled procedural macro exported by a
// `proc-macro = true` dependency crate.
type ProcMacroSpec struct {
	Crate       string   // Rust crate name (e.g. "my_macros")
	Kind        string   // "derive", "attr", or "bang"
	ExportName  string   // exported macro / derive trait name
	FnName      string   // Rust function name inside the proc-macro crate
	BinPath     string   // compiled native host runner binary
	HelperAttrs []string // derive helper attributes from `attributes(...)`
}

func (in *Interp) registerProcMacros(specs []ProcMacroSpec) {
	if len(specs) == 0 {
		return
	}
	if in.g.externs == nil {
		in.g.externs = map[string]*Crate{}
	}
	if in.g.procMacroDerives == nil {
		in.g.procMacroDerives = map[string]*ProcMacroSpec{}
	}
	if in.g.procMacroAttrs == nil {
		in.g.procMacroAttrs = map[string]*ProcMacroSpec{}
	}
	if in.g.procMacroHelpers == nil {
		in.g.procMacroHelpers = map[string]bool{}
	}
	if in.g.procMacroCache == nil {
		in.g.procMacroCache = map[string]string{}
	}
	for i := range specs {
		sp := specs[i]
		ext, ok := in.g.externs[sp.Crate]
		if !ok {
			ext = &Crate{Name: sp.Crate, Edition: syntax.Edition2021}
			root := newModule(sp.Crate, nil, ext)
			root.Path = "crate"
			ext.Root = root
			in.g.externs[sp.Crate] = ext
		}
		md := &MacroDef{Name: sp.ExportName, mod: ext.Root, procMacro: &sp}
		ext.Root.Macros[sp.ExportName] = md
		switch sp.Kind {
		case "derive":
			in.g.procMacroDerives[sp.ExportName] = &sp
			in.g.procMacroDerives[sp.Crate+"::"+sp.ExportName] = &sp
			for _, ha := range sp.HelperAttrs {
				in.g.procMacroHelpers[ha] = true
			}
		case "attr":
			in.g.procMacroAttrs[sp.ExportName] = &sp
			in.g.procMacroAttrs[sp.Crate+"::"+sp.ExportName] = &sp
		}
	}
}

func splitAttrPath(attrPath string) *syntax.Path {
	global := strings.HasPrefix(attrPath, "::")
	trimmed := strings.TrimPrefix(attrPath, "::")
	parts := strings.Split(trimmed, "::")
	segs := make([]syntax.PathSegment, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			segs = append(segs, syntax.PathSegment{Name: p})
		}
	}
	if len(segs) == 0 {
		return nil
	}
	return &syntax.Path{Global: global, Segments: segs}
}

func (in *Interp) findAttrProcMacro(m *Module, attrPath string) *ProcMacroSpec {
	if len(in.g.procMacroAttrs) == 0 {
		return nil
	}
	if sp := in.g.procMacroAttrs[attrPath]; sp != nil {
		return sp
	}
	if m != nil {
		if path := splitAttrPath(attrPath); path != nil {
			if md := in.findMacro(path, m); md != nil && md.procMacro != nil && md.procMacro.Kind == "attr" {
				return md.procMacro
			}
		}
	}
	return nil
}

func (in *Interp) findDeriveProcMacro(m *Module, pathStr string) *ProcMacroSpec {
	if len(in.g.procMacroDerives) == 0 {
		return nil
	}
	if sp := in.g.procMacroDerives[pathStr]; sp != nil {
		return sp
	}
	if m != nil {
		if path := splitAttrPath(pathStr); path != nil {
			if md := in.findMacro(path, m); md != nil && md.procMacro != nil && md.procMacro.Kind == "derive" {
				return md.procMacro
			}
		}
	}
	return nil
}

func (in *Interp) invokeProcMacro(spec *ProcMacroSpec, attrText, itemText string) string {
	key := spec.BinPath + "\x00" + spec.Kind + "\x00" + spec.FnName + "\x00" + attrText + "\x00" + itemText
	if cached, ok := in.g.procMacroCache[key]; ok {
		return cached
	}
	tmpDir, err := os.MkdirTemp("", "gorust-pm-call-*")
	if err != nil {
		failNoCode(syntax.Pos{}, "proc-macro `%s` temp dir failed: %v", spec.ExportName, err)
	}
	defer os.RemoveAll(tmpDir)
	inPath := tmpDir + "/in.rs"
	attrPath := tmpDir + "/attr.rs"
	outPath := tmpDir + "/out.rs"
	if err := os.WriteFile(inPath, []byte(itemText), 0o600); err != nil {
		failNoCode(syntax.Pos{}, "proc-macro `%s` write input failed: %v", spec.ExportName, err)
	}
	if err := os.WriteFile(attrPath, []byte(attrText), 0o600); err != nil {
		failNoCode(syntax.Pos{}, "proc-macro `%s` write attr failed: %v", spec.ExportName, err)
	}
	cmd := exec.Command(spec.BinPath, spec.Kind, spec.FnName, inPath, attrPath, outPath)
	// rustc lets a proc macro's eprintln! reach the terminal; keep a copy
	// for the failure report.
	var errBuf bytes.Buffer
	cmd.Stderr = io.MultiWriter(os.Stderr, &errBuf)
	outBytes, err := cmd.Output()
	if err != nil {
		failNoCode(syntax.Pos{}, "proc-macro `%s` failed: %v\n%s%s", spec.ExportName, err, string(outBytes), errBuf.String())
	}
	resBytes, err := os.ReadFile(outPath)
	if err != nil {
		failNoCode(syntax.Pos{}, "proc-macro `%s` read output failed: %v", spec.ExportName, err)
	}
	res := string(resBytes)
	if os.Getenv("GORUST_DUMP_PROCMACRO") != "" {
		fmt.Fprintf(os.Stderr, "[proc-macro %s] input:\n%s\n[proc-macro %s] output:\n%s\n", spec.ExportName, itemText, spec.ExportName, res)
	}
	in.g.procMacroCache[key] = res
	return res
}

func tokensToSource(toks []syntax.Token) string {
	var b strings.Builder
	for i, t := range toks {
		if t.Kind == syntax.EOF {
			break
		}
		// Only a joint punctuation pair keeps its tokens together: words
		// substituted by a macro (`$($s:tt)*` of `_ _ _`, tokio's select!)
		// carry meaningless Joint flags and would re-lex as one.
		if i > 0 && !(toks[i-1].Joint && toks[i-1].Kind == syntax.Punct && t.Kind == syntax.Punct) {
			b.WriteByte(' ')
		}
		if t.Kind == syntax.Interp {
			// A `$bind:pat` fragment passed on to a proc macro
			// (tokio's select! into select_priv_clean_pattern!): its tokens.
			b.WriteString(tokensToSource(t.Orig))
			continue
		}
		b.WriteString(t.Text)
	}
	return b.String()
}

func attrInnerTokens(toks []syntax.Token) string {
	if len(toks) >= 2 && toks[0].Is("(") && toks[len(toks)-1].Is(")") {
		return tokensToSource(toks[1 : len(toks)-1])
	}
	if len(toks) >= 2 && toks[0].Is("=") {
		return tokensToSource(toks[1:])
	}
	return tokensToSource(toks)
}

func formatAttr(a syntax.Attr) string {
	var b strings.Builder
	if a.Inner {
		b.WriteString("#![")
	} else {
		b.WriteString("#[")
	}
	b.WriteString(a.Path)
	if len(a.Tokens) > 0 {
		b.WriteString(tokensToSource(a.Tokens))
	}
	b.WriteString("]")
	return b.String()
}

func posByteOffset(src string, pos syntax.Pos) int {
	if pos.Line <= 1 {
		col := int(pos.Col) - 1
		if col < 0 {
			col = 0
		}
		if col > len(src) {
			return len(src)
		}
		return col
	}
	line := int32(1)
	off := 0
	for off < len(src) && line < pos.Line {
		if src[off] == '\n' {
			line++
		}
		off++
	}
	col := int(pos.Col) - 1
	if col > 0 {
		off += col
	}
	if off > len(src) {
		return len(src)
	}
	return off
}

func (in *Interp) extractItemSource(m *Module, it syntax.Item, stripAttr string) string {
	var prefix strings.Builder
	for _, a := range itemAttrs(it) {
		if a.Path == stripAttr {
			continue
		}
		if stripAttr == "derive" && a.Path == "derive" {
			continue
		}
		prefix.WriteString(formatAttr(a))
		prefix.WriteByte('\n')
	}
	var src string
	if in.g.itemSources != nil {
		src = in.g.itemSources[it]
	}
	if src == "" && m != nil && m.File != "" && in.g.fileSources != nil {
		src = in.g.fileSources[m.File]
	}
	if src == "" && in.g.fileSources != nil {
		src = in.g.fileSources[in.g.file]
	}
	pos := it.ItemPos()
	if src != "" && pos.Line > 0 {
		startOff := posByteOffset(src, pos)
		if startOff < len(src) {
			sub := src[startOff:]
			toks, err := syntax.Lex(in.g.file, sub, in.g.edition)
			if err == nil && len(toks) > 0 {
				depth := 0
				endIdx := len(toks) - 1
				for i, t := range toks {
					if t.Kind == syntax.EOF {
						endIdx = i
						break
					}
					switch t.Text {
					case "{", "(", "[":
						depth++
					case "}", ")", "]":
						if depth > 0 {
							depth--
						}
						if depth == 0 && t.Text == "}" {
							endIdx = i + 1
							goto doneScan
						}
					case ";":
						if depth == 0 {
							endIdx = i + 1
							goto doneScan
						}
					}
				}
			doneScan:
				prefix.WriteString(tokensToSource(toks[:endIdx]))
				return prefix.String()
			}
		}
	}
	return prefix.String()
}

// expandItemProcMacros handles attribute proc-macros (replacing the item) and
// custom derive proc-macros (appending generated items after the item).
// Returns (handled=true) when an attribute proc-macro replaced the item.
func (in *Interp) expandAttrProcMacro(m *Module, it syntax.Item) bool {
	if len(in.g.procMacroAttrs) == 0 {
		return false
	}
	for _, a := range itemAttrs(it) {
		if spec := in.findAttrProcMacro(m, a.Path); spec != nil {
			attrArgs := attrInnerTokens(a.Tokens)
			itemSrc := in.extractItemSource(m, it, a.Path)
			expanded := in.invokeProcMacro(spec, attrArgs, itemSrc)
			f, err := syntax.ParseFile(fmt.Sprintf("<proc-macro:%s>", spec.ExportName), expanded, in.g.edition)
			if err != nil {
				failNoCode(a.Pos, "proc-macro attribute `#[%s]` produced invalid Rust: %v\n%s", a.Path, err, expanded)
			}
			in.g.inMacroExpand++
			defer func() { in.g.inMacroExpand-- }()
			if in.g.itemSources == nil {
				in.g.itemSources = map[syntax.Item]string{}
			}
			for _, sub := range f.Items {
				in.g.itemSources[sub] = expanded
				in.collectItem(m, sub)
			}
			return true
		}
	}
	return false
}

func (in *Interp) expandDeriveProcMacros(m *Module, it syntax.Item) {
	if len(in.g.procMacroDerives) == 0 {
		return
	}
	for _, a := range itemAttrs(it) {
		if a.Path != "derive" {
			continue
		}
		_, list, isList, _, _ := attrForm(a.Tokens)
		if !isList {
			continue
		}
		for _, entry := range list {
			var parts []string
			for _, t := range entry {
				if t.Kind == syntax.Ident {
					parts = append(parts, t.Text)
				}
			}
			if len(parts) == 0 {
				continue
			}
			pathStr := strings.Join(parts, "::")
			spec := in.findDeriveProcMacro(m, pathStr)
			if spec == nil {
				continue
			}
			itemSrc := in.extractItemSource(m, it, "derive")
			expanded := in.invokeProcMacro(spec, "", itemSrc)
			f, err := syntax.ParseFile(fmt.Sprintf("<proc-macro-derive:%s>", spec.ExportName), expanded, in.g.edition)
			if err != nil {
				failNoCode(a.Pos, "proc-macro derive `%s` produced invalid Rust: %v\n%s", pathStr, err, expanded)
			}
			in.g.inMacroExpand++
			for _, sub := range f.Items {
				in.collectItem(m, sub)
			}
			in.g.inMacroExpand--
		}
	}
}
