package cargo

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	cgen "github.com/TechDufus/go-rust/codegen/c"
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// procMacroRuntimeSrc is the built-in `proc_macro` crate compiled natively into
// each proc-macro host binary so user proc-macro crates can write standard
// `extern crate proc_macro; use proc_macro::{TokenStream, TokenTree, ...};`.
const procMacroRuntimeSrc = `
use std::fmt;
use std::str::FromStr;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Span;

impl Span {
    pub fn call_site() -> Span { Span }
    pub fn mixed_site() -> Span { Span }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Delimiter {
    Parenthesis,
    Brace,
    Bracket,
    None,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Spacing {
    Alone,
    Joint,
}

#[derive(Clone, Debug)]
pub struct Ident {
    name: String,
    span: Span,
}

impl Ident {
    pub fn new(string: &str, span: Span) -> Ident {
        Ident { name: string.to_string(), span }
    }
    pub fn span(&self) -> Span { self.span }
    pub fn set_span(&mut self, span: Span) { self.span = span; }
    pub fn to_string(&self) -> String { self.name.clone() }
}

impl fmt::Display for Ident {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.name)
    }
}

#[derive(Clone, Copy, Debug)]
pub struct Punct {
    ch: char,
    spacing: Spacing,
    span: Span,
}

impl Punct {
    pub fn new(ch: char, spacing: Spacing) -> Punct {
        Punct { ch, spacing, span: Span }
    }
    pub fn as_char(&self) -> char { self.ch }
    pub fn spacing(&self) -> Spacing { self.spacing }
    pub fn span(&self) -> Span { self.span }
    pub fn set_span(&mut self, span: Span) { self.span = span; }
}

impl fmt::Display for Punct {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let mut s = String::new();
        s.push(self.ch);
        f.write_str(&s)
    }
}

#[derive(Clone, Debug)]
pub struct Literal {
    text: String,
    span: Span,
}

impl Literal {
    pub fn string(string: &str) -> Literal {
        let mut s = String::from("\"");
        for ch in string.chars() {
            if ch == '"' || ch == '\\' {
                s.push('\\');
            }
            s.push(ch);
        }
        s.push('"');
        Literal { text: s, span: Span }
    }
    pub fn i32_unsuffixed(n: i32) -> Literal {
        Literal { text: format!("{}", n), span: Span }
    }
    pub fn usize_unsuffixed(n: usize) -> Literal {
        Literal { text: format!("{}", n), span: Span }
    }
    pub fn span(&self) -> Span { self.span }
    pub fn to_string(&self) -> String { self.text.clone() }
}

impl fmt::Display for Literal {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.text)
    }
}

#[derive(Clone, Debug)]
pub struct Group {
    delimiter: Delimiter,
    stream: TokenStream,
    span: Span,
}

impl Group {
    pub fn new(delimiter: Delimiter, stream: TokenStream) -> Group {
        Group { delimiter, stream, span: Span }
    }
    pub fn delimiter(&self) -> Delimiter { self.delimiter }
    pub fn stream(&self) -> TokenStream { self.stream.clone() }
    pub fn span(&self) -> Span { self.span }
}

impl fmt::Display for Group {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let (open, close) = match self.delimiter {
            Delimiter::Parenthesis => ("(", ")"),
            Delimiter::Brace => ("{", "}"),
            Delimiter::Bracket => ("[", "]"),
            Delimiter::None => ("", ""),
        };
        f.write_str(open)?;
        f.write_str(&self.stream.raw)?;
        f.write_str(close)
    }
}

#[derive(Clone, Debug)]
pub enum TokenTree {
    Group(Group),
    Ident(Ident),
    Punct(Punct),
    Literal(Literal),
}

impl TokenTree {
    pub fn to_string(&self) -> String {
        match self {
            TokenTree::Group(g) => {
                let (open, close) = match g.delimiter {
                    Delimiter::Parenthesis => ("(", ")"),
                    Delimiter::Brace => ("{", "}"),
                    Delimiter::Bracket => ("[", "]"),
                    Delimiter::None => ("", ""),
                };
                format!("{}{}{}", open, g.stream.raw, close)
            }
            TokenTree::Ident(i) => i.name.clone(),
            TokenTree::Punct(p) => {
                let mut s = String::new();
                s.push(p.ch);
                s
            }
            TokenTree::Literal(l) => l.text.clone(),
        }
    }
}

impl fmt::Display for TokenTree {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.to_string())
    }
}

#[derive(Clone, Debug)]
pub struct LexError {
    msg: String,
}

impl fmt::Display for LexError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.msg)
    }
}

#[derive(Clone, Debug)]
pub struct TokenStream {
    raw: String,
    // glue: the last pushed tree was a Joint punct (` + "`::`" + `, ` + "`=>`" + `), so the
    // next one follows without a space.
    glue: bool,
}

impl Default for TokenStream {
    fn default() -> TokenStream {
        TokenStream::new()
    }
}

impl TokenStream {
    pub fn new() -> TokenStream {
        TokenStream { raw: String::new(), glue: false }
    }
    pub fn from_raw(raw: String) -> TokenStream {
        TokenStream { raw, glue: false }
    }
    pub fn is_empty(&self) -> bool {
        self.raw.trim().is_empty()
    }
    pub fn to_string(&self) -> String {
        self.raw.clone()
    }
    fn push_raw(&mut self, s: &str, glue: bool) {
        if !self.raw.is_empty() && !s.is_empty() && !self.glue {
            self.raw.push(' ');
        }
        self.raw.push_str(s);
        self.glue = glue;
    }
    fn push_tree(&mut self, tt: TokenTree) {
        let glue = match &tt {
            TokenTree::Punct(p) => p.spacing == Spacing::Joint,
            _ => false,
        };
        self.push_raw(&tt.to_string(), glue);
    }
}

impl Extend<TokenTree> for TokenStream {
    fn extend<I: IntoIterator<Item = TokenTree>>(&mut self, iter: I) {
        for tt in iter {
            self.push_tree(tt);
        }
    }
}

impl Extend<TokenStream> for TokenStream {
    fn extend<I: IntoIterator<Item = TokenStream>>(&mut self, iter: I) {
        for ts in iter {
            self.push_raw(&ts.raw, ts.glue);
        }
    }
}

impl std::iter::FromIterator<TokenTree> for TokenStream {
    fn from_iter<I: IntoIterator<Item = TokenTree>>(iter: I) -> TokenStream {
        let mut ts = TokenStream::new();
        for tt in iter {
            ts.push_tree(tt);
        }
        ts
    }
}

impl std::iter::FromIterator<TokenStream> for TokenStream {
    fn from_iter<I: IntoIterator<Item = TokenStream>>(iter: I) -> TokenStream {
        let mut ts = TokenStream::new();
        for s in iter {
            ts.push_raw(&s.raw, s.glue);
        }
        ts
    }
}

impl fmt::Display for TokenStream {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.raw)
    }
}

impl FromStr for TokenStream {
    type Err = LexError;
    fn from_str(s: &str) -> Result<TokenStream, LexError> {
        Ok(TokenStream { raw: s.to_string(), glue: false })
    }
}

impl From<TokenTree> for TokenStream {
    fn from(tt: TokenTree) -> TokenStream {
        let mut ts = TokenStream::new();
        ts.push_tree(tt);
        ts
    }
}

pub struct IntoIter {
    items: Vec<TokenTree>,
    pos: usize,
}

impl Iterator for IntoIter {
    type Item = TokenTree;
    fn next(&mut self) -> Option<TokenTree> {
        if self.pos < self.items.len() {
            let item = self.items[self.pos].clone();
            self.pos += 1;
            Some(item)
        } else {
            None
        }
    }
}

fn is_ident_start(c: char) -> bool {
    c == '_' || c.is_alphabetic()
}

fn is_ident_cont(c: char) -> bool {
    c == '_' || c.is_alphanumeric()
}

fn tokenize_raw(src: &str) -> Vec<TokenTree> {
    let chars: Vec<char> = src.chars().collect();
    let n = chars.len();
    let mut i = 0usize;
    let mut out: Vec<TokenTree> = Vec::new();
    while i < n {
        let c = chars[i];
        if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
            i += 1;
            continue;
        }
        // Line comment
        if c == '/' && i + 1 < n && chars[i + 1] == '/' {
            while i < n && chars[i] != '\n' {
                i += 1;
            }
            continue;
        }
        // Delimited groups
        if c == '(' || c == '{' || c == '[' {
            let (delim, close_ch) = if c == '(' {
                (Delimiter::Parenthesis, ')')
            } else if c == '{' {
                (Delimiter::Brace, '}')
            } else {
                (Delimiter::Bracket, ']')
            };
            i += 1;
            let mut depth = 1usize;
            let mut inner = String::new();
            while i < n && depth > 0 {
                let ch = chars[i];
                if ch == '"' {
                    inner.push(ch);
                    i += 1;
                    while i < n {
                        let sc = chars[i];
                        inner.push(sc);
                        i += 1;
                        if sc == '\\' && i < n {
                            inner.push(chars[i]);
                            i += 1;
                        } else if sc == '"' {
                            break;
                        }
                    }
                    continue;
                }
                if ch == c {
                    depth += 1;
                    inner.push(ch);
                } else if ch == close_ch {
                    depth -= 1;
                    if depth > 0 {
                        inner.push(ch);
                    }
                } else {
                    inner.push(ch);
                }
                i += 1;
            }
            out.push(TokenTree::Group(Group::new(delim, TokenStream::from_raw(inner))));
            continue;
        }
        // String literal
        if c == '"' {
            let mut lit = String::new();
            lit.push(c);
            i += 1;
            while i < n {
                let sc = chars[i];
                lit.push(sc);
                i += 1;
                if sc == '\\' && i < n {
                    lit.push(chars[i]);
                    i += 1;
                } else if sc == '"' {
                    break;
                }
            }
            out.push(TokenTree::Literal(Literal { text: lit, span: Span }));
            continue;
        }
        // Numeric literal
        if c >= '0' && c <= '9' {
            let mut lit = String::new();
            while i < n && (is_ident_cont(chars[i]) || chars[i] == '.') {
                lit.push(chars[i]);
                i += 1;
            }
            out.push(TokenTree::Literal(Literal { text: lit, span: Span }));
            continue;
        }
        // Identifier
        if is_ident_start(c) {
            let mut id = String::new();
            while i < n && is_ident_cont(chars[i]) {
                id.push(chars[i]);
                i += 1;
            }
            out.push(TokenTree::Ident(Ident::new(&id, Span)));
            continue;
        }
        // Punct
        let sp = if i + 1 < n && chars[i + 1] != ' ' && chars[i + 1] != '\t' && chars[i + 1] != '\n' && chars[i + 1] != '\r' {
            Spacing::Joint
        } else {
            Spacing::Alone
        };
        out.push(TokenTree::Punct(Punct::new(c, sp)));
        i += 1;
    }
    out
}

impl IntoIterator for TokenStream {
    type Item = TokenTree;
    type IntoIter = IntoIter;
    fn into_iter(self) -> IntoIter {
        IntoIter { items: tokenize_raw(&self.raw), pos: 0 }
    }
}
`

// procMacroRuntimeExtern writes the built-in `proc_macro` crate to a fresh
// temporary directory and returns its extern spec and the directory.
func procMacroRuntimeExtern() (interp.ExternCrateSpec, string, error) {
	dir, err := os.MkdirTemp("", "gorust-proc_macro-*")
	if err != nil {
		return interp.ExternCrateSpec{}, "", err
	}
	path := filepath.Join(dir, "proc_macro.rs")
	if err := os.WriteFile(path, []byte(procMacroRuntimeSrc), 0o644); err != nil {
		os.RemoveAll(dir)
		return interp.ExternCrateSpec{}, "", err
	}
	return interp.ExternCrateSpec{Name: "proc_macro", Path: path, Edition: syntax.Edition2021}, dir, nil
}

type discoveredProcMacro struct {
	Kind        string // "derive", "attr", "bang"
	ExportName  string
	FnName      string
	HelperAttrs []string
}

func discoverProcMacros(libPath string, ed syntax.Edition) ([]discoveredProcMacro, error) {
	data, err := os.ReadFile(libPath)
	if err != nil {
		return nil, err
	}
	f, err := syntax.ParseFile(libPath, string(data), ed)
	if err != nil {
		return nil, err
	}
	var out []discoveredProcMacro
	for _, it := range f.Items {
		fn, ok := it.(*syntax.FnItem)
		if !ok {
			continue
		}
		for _, a := range fn.Attrs {
			switch a.Path {
			case "proc_macro":
				out = append(out, discoveredProcMacro{
					Kind:       "bang",
					ExportName: fn.Name,
					FnName:     fn.Name,
				})
			case "proc_macro_attribute":
				out = append(out, discoveredProcMacro{
					Kind:       "attr",
					ExportName: fn.Name,
					FnName:     fn.Name,
				})
			case "proc_macro_derive":
				exportName, helpers := parseProcMacroDeriveAttr(a.Tokens)
				if exportName != "" {
					out = append(out, discoveredProcMacro{
						Kind:        "derive",
						ExportName:  exportName,
						FnName:      fn.Name,
						HelperAttrs: helpers,
					})
				}
			}
		}
	}
	return out, nil
}

func parseProcMacroDeriveAttr(toks []syntax.Token) (string, []string) {
	// Tokens look like: ( TraitName ) or ( TraitName , attributes ( a , b ) )
	var inner []syntax.Token
	if len(toks) >= 2 && toks[0].Is("(") && toks[len(toks)-1].Is(")") {
		inner = toks[1 : len(toks)-1]
	} else {
		inner = toks
	}
	var exportName string
	var helpers []string
	for i := 0; i < len(inner); i++ {
		t := inner[i]
		if exportName == "" && t.Kind == syntax.Ident {
			exportName = t.Text
			continue
		}
		if t.Kind == syntax.Ident && t.Text == "attributes" && i+1 < len(inner) && inner[i+1].Is("(") {
			i += 2
			for i < len(inner) && !inner[i].Is(")") {
				if inner[i].Kind == syntax.Ident {
					helpers = append(helpers, inner[i].Text)
				}
				i++
			}
		}
	}
	return exportName, helpers
}

// stripProcMacroAttrs replaces #[proc_macro], #[proc_macro_derive(...)], and
// #[proc_macro_attribute] attributes with spaces so the proc-macro crate can
// be compiled natively as a normal Rust library linked into the host runner.
func stripProcMacroAttrs(src string) string {
	var b strings.Builder
	i := 0
	for i < len(src) {
		if i+1 < len(src) && src[i] == '#' && src[i+1] == '[' {
			rest := strings.TrimLeft(src[i+2:], " \t\r\n")
			if strings.HasPrefix(rest, "proc_macro_derive") || strings.HasPrefix(rest, "proc_macro_attribute") ||
				(strings.HasPrefix(rest, "proc_macro") && len(rest) > len("proc_macro") && (rest[len("proc_macro")] == ']' || rest[len("proc_macro")] == ' ' || rest[len("proc_macro")] == '\t' || rest[len("proc_macro")] == '\n')) {
				// Skip balanced #[ ... ]
				depth := 0
				j := i + 1
				for j < len(src) {
					if src[j] == '[' {
						depth++
					} else if src[j] == ']' {
						depth--
						if depth == 0 {
							j++
							break
						}
					}
					j++
				}
				// Preserve newlines for accurate diagnostics.
				for k := i; k < j; k++ {
					if src[k] == '\n' {
						b.WriteByte('\n')
					} else {
						b.WriteByte(' ')
					}
				}
				i = j
				continue
			}
		}
		b.WriteByte(src[i])
		i++
	}
	return b.String()
}

// compileProcMacroCrate compiles a `proc-macro = true` crate into a native host
// runner binary using gorust itself, returning its ProcMacroSpecs and the temp
// directory to clean up when the parent build finishes.
func compileProcMacroCrate(rc *resolvedCrate, depExterns []interp.ExternCrateSpec, release bool, stderr io.Writer) ([]interp.ProcMacroSpec, string, error) {
	m := rc.Manifest
	if m.LibPath == "" {
		return nil, "", fmt.Errorf("proc-macro crate `%s` has no lib.rs", m.Name)
	}
	ed := m.Edition
	if ed == 0 {
		ed = syntax.Edition2021
	}
	discovered, err := discoverProcMacros(m.LibPath, ed)
	if err != nil {
		return nil, "", fmt.Errorf("proc-macro crate `%s`: %w", m.Name, err)
	}
	if len(discovered) == 0 {
		return nil, "", nil
	}

	tmpDir, err := os.MkdirTemp("", "gorust-procmacro-"+rc.Alias+"-*")
	if err != nil {
		return nil, "", err
	}

	pmRuntimePath := filepath.Join(tmpDir, "proc_macro.rs")
	if err := os.WriteFile(pmRuntimePath, []byte(procMacroRuntimeSrc), 0o644); err != nil {
		os.RemoveAll(tmpDir)
		return nil, "", err
	}

	rawLib, err := os.ReadFile(m.LibPath)
	if err != nil {
		os.RemoveAll(tmpDir)
		return nil, "", err
	}
	cleanLib := stripProcMacroAttrs(string(rawLib))
	cleanLibPath := filepath.Join(tmpDir, "pm_lib.rs")
	if err := os.WriteFile(cleanLibPath, []byte(cleanLib), 0o644); err != nil {
		os.RemoveAll(tmpDir)
		return nil, "", err
	}

	// Symlink all sibling files and module subdirectories from the proc-macro crate's src/ dir.
	srcDir := filepath.Dir(m.LibPath)
	if entries, err := os.ReadDir(srcDir); err == nil {
		for _, ent := range entries {
			if ent.Name() == filepath.Base(m.LibPath) {
				continue
			}
			srcPath := filepath.Join(srcDir, ent.Name())
			dstPath := filepath.Join(tmpDir, ent.Name())
			if err := os.Symlink(srcPath, dstPath); err != nil && !ent.IsDir() {
				if subBytes, rerr := os.ReadFile(srcPath); rerr == nil {
					_ = os.WriteFile(dstPath, subBytes, 0o644)
				}
			}
		}
	}

	var hostSrc strings.Builder
	fmt.Fprintf(&hostSrc, "extern crate proc_macro;\n")
	fmt.Fprintf(&hostSrc, "extern crate %s;\n", rc.Alias)
	fmt.Fprintf(&hostSrc, "use proc_macro::TokenStream;\n\n")
	fmt.Fprintf(&hostSrc, "fn main() {\n")
	fmt.Fprintf(&hostSrc, "    let args: Vec<String> = std::env::args().collect();\n")
	fmt.Fprintf(&hostSrc, "    let kind = args[1].as_str();\n")
	fmt.Fprintf(&hostSrc, "    let fn_name = args[2].as_str();\n")
	fmt.Fprintf(&hostSrc, "    let in_src = std::fs::read_to_string(&args[3]).unwrap();\n")
	fmt.Fprintf(&hostSrc, "    let attr_src = std::fs::read_to_string(&args[4]).unwrap();\n")
	fmt.Fprintf(&hostSrc, "    let out_path = args[5].as_str();\n")
	fmt.Fprintf(&hostSrc, "    let input = TokenStream::from_raw(in_src);\n")
	fmt.Fprintf(&hostSrc, "    let attr = TokenStream::from_raw(attr_src);\n")
	fmt.Fprintf(&hostSrc, "    let result: TokenStream = ")
	for i, dm := range discovered {
		if i > 0 {
			hostSrc.WriteString(" else ")
		}
		if dm.Kind == "attr" {
			fmt.Fprintf(&hostSrc, "if kind == %q && fn_name == %q { %s::%s(attr, input) }", dm.Kind, dm.FnName, rc.Alias, dm.FnName)
		} else {
			fmt.Fprintf(&hostSrc, "if kind == %q && fn_name == %q { %s::%s(input) }", dm.Kind, dm.FnName, rc.Alias, dm.FnName)
		}
	}
	fmt.Fprintf(&hostSrc, " else { panic!(\"unknown proc-macro\") };\n")
	fmt.Fprintf(&hostSrc, "    std::fs::write(out_path, result.to_string().as_str()).unwrap();\n")
	fmt.Fprintf(&hostSrc, "}\n")

	hostPath := filepath.Join(tmpDir, "host_main.rs")
	if err := os.WriteFile(hostPath, []byte(hostSrc.String()), 0o644); err != nil {
		os.RemoveAll(tmpDir)
		return nil, "", err
	}

	binPath := filepath.Join(tmpDir, rc.Alias+"_pm_host")
	cfgs := append([]string{}, rc.Cfgs...)
	for f := range rc.Features {
		cfgs = append(cfgs, fmt.Sprintf(`feature="%s"`, f))
	}
	pmExterns := []interp.ExternCrateSpec{
		{Name: "proc_macro", Path: pmRuntimePath, Edition: syntax.Edition2021},
	}
	pmExterns = append(pmExterns, depExterns...)
	vMaj, vMin, vPat, vPre := splitSemver(m.Version)
	pmEnvs := map[string]string{
		"CARGO_PKG_NAME":          m.Name,
		"CARGO_PKG_VERSION":       m.Version,
		"CARGO_PKG_VERSION_MAJOR": vMaj,
		"CARGO_PKG_VERSION_MINOR": vMin,
		"CARGO_PKG_VERSION_PATCH": vPat,
		"CARGO_PKG_VERSION_PRE":   vPre,
		"CARGO_MANIFEST_DIR":      m.Dir,
	}
	pmExterns = append(pmExterns, interp.ExternCrateSpec{
		Name:    rc.Alias,
		Path:    cleanLibPath,
		Edition: ed,
		Cfg:     cfgs,
		Envs:    pmEnvs,
	})

	var errBuf strings.Builder
	code := cgen.Build(hostPath, hostSrc.String(), cgen.BuildOptions{
		Edition:  syntax.Edition2021,
		Externs:  pmExterns,
		Optimize: release,
		Output:   binPath,
		Emit:     "bin",
	}, io.Discard, &errBuf)
	if code != 0 {
		os.RemoveAll(tmpDir)
		return nil, "", fmt.Errorf("compiling proc-macro crate `%s` failed:\n%s", m.Name, errBuf.String())
	}

	var specs []interp.ProcMacroSpec
	for _, dm := range discovered {
		specs = append(specs, interp.ProcMacroSpec{
			Crate:       rc.Alias,
			Kind:        dm.Kind,
			ExportName:  dm.ExportName,
			FnName:      dm.FnName,
			BinPath:     binPath,
			HelperAttrs: dm.HelperAttrs,
		})
	}
	return specs, tmpDir, nil
}
