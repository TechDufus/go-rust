package syntax

import (
	"strings"
	"testing"
)

// TestParseErrors pins programs rustc rejects while lexing or parsing,
// with the start of rustc's message, and look-alikes it accepts.
func TestParseErrors(t *testing.T) {
	bad := []struct{ src, msg string }{
		{"fn main() { let extern = 0; }", "expected identifier, found keyword `extern`"},
		{"fn main() { let become = 0; }", "expected identifier, found keyword `become`"},
		{"fn main() { let x = 2; if x<-1 {} }", "unexpected token: `<-`"},
		{"fn main() { let y = 2.0E; }", "expected at least one digit in exponent"},
		{"fn main() { let y = 1e+; }", "expected at least one digit in exponent"},
		{"fn main() { let r#self = 1; }", "`self` cannot be a raw identifier"},
		{"fn main() { let r#_ = 1; }", "`_` cannot be a raw identifier"},
		{"fn f<'r#_>() {}", "`_` cannot be a raw lifetime"},
		{"fn f<'r#self>() {}", "`self` cannot be a raw lifetime"},
		{"fn f<'let>() {}", "lifetimes cannot use keyword names"},
		{"macro_rules! m { ($($t:tt)*) => {}; } fn main() { m!(foo#bar); }", "prefix `foo` is unknown"},
		{"macro_rules! m { ($($t:tt)*) => {}; } fn main() { m!('foo#bar); }", "prefix `'foo` is unknown"},
		{"fn main() { let _ = \"hi\"_; }", "underscore literal suffix is not allowed"},
		{"fn main() { let _ = c\"\\0\"; }", "null characters in C string literals are not supported"},
		{"fn main() { let _ = '\\u{_10FFFF}'; }", "invalid start of unicode escape"},
		{"/// doc\rwith cr\nfn main() {}", "bare CR not allowed in doc-comment"},
		{"fn main() { let _ = 1_is; }", "invalid suffix `is` for number literal"},
		{"fn main() { let _ = 0X10; }", "invalid suffix `X10` for number literal"},
		{"extern \"C\" { const A: u8; }", "extern items cannot be `const`"},
		{"fn main() { let mut _ = 0; }", "`mut` must be followed by a named binding"},
		{"fn main() { let _ = S { 0, 1 }; }", "expected identifier, found `0`"},
		{"fn main() { let Some(x) = { Some(1) } else { return }; }", "right curly brace `}` before `else`"},
		{"fn main() { let true = true && false else { return }; }", "a `&&` expression cannot be directly assigned in `let...else`"},
		{"fn f(x: i32, self: i32) {}", "unexpected `self` parameter in function"},
		{"type F = for<'a, 'b: 'a> fn(&'a i32, &'b i32);", "bounds cannot be used in this context"},
		{"fn f() -> impl 'static {}", "at least one trait must be specified"},
		{"fn f(_: impl Sized + use<>) {}", "`use<...>` precise capturing syntax not allowed"},
		{"#[allow[foo]] fn main() {}", "wrong meta list delimiters"},
		{"#[cfg(target-os = \"linux\")] fn main() {}", "expected one of `(`, `,`, `::`, or `=`, found `-`"},
		{"fn main() { m::for(); }", "expected identifier, found keyword `for`"},
		{"fn main() { foo::<T>!(); }", "generic arguments in macro path"},
	}
	for _, c := range bad {
		_, err := ParseFile("t.rs", c.src, Edition2021)
		if err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%q: got %v, want %q", c.src, err, c.msg)
		}
	}
	good := []string{
		"fn main() { let x = 2; if x < -1 {} }",
		"struct R<const A: i8, const B: i8>; fn f(_: R<-5, 5>) {}",
		"fn main() { let y = 2.0e3; let z = 1e10; }",
		"fn main() { let self_ = 1; let r#extern = 2; }",
		"fn f(x: Option<u8>) { match x { Some(v) => {}, None => {} } }",
		"fn f() { let _ = [0; _]; (_, _) = (1, 2); }",
		"macro_rules! sink { ($tt:tt) => {()}; } fn main() { sink!(\"Foo\"__); }",
	}
	for _, src := range good {
		if _, err := ParseFile("t.rs", src, Edition2021); err != nil {
			t.Errorf("%q: %v", src, err)
		}
	}
	if _, err := ParseFile("t.rs", "fn main() { let async = 1; }", Edition2015); err != nil {
		t.Errorf("2015 `async` binding: %v", err)
	}
	if _, err := ParseFile("t.rs", "macro_rules! m { ($($t:tt)*) => {}; } fn main() { m!(foo#bar); }", Edition2018); err != nil {
		t.Errorf("2018 prefix: %v", err)
	}
}

// TestCodedParseErrors pins rustc's code and position for doc comments that
// document nothing and for unterminated literals and comments.
func TestCodedParseErrors(t *testing.T) {
	cases := []struct {
		src, code string
		pos       Pos
	}{
		{"fn f() {\n    /// nothing\n}\n", "E0585", Pos{2, 5}},
		{"struct S {\n    a: u8,\n    /// nothing\n}\n", "E0585", Pos{3, 5}},
		{"trait T {\n    fn f();\n    /// nothing\n}\n", "E0584", Pos{3, 5}},
		{"fn f() {}\n//! inner\n", "E0753", Pos{2, 1}},
		{"fn main() {\n    let s = r#\"open;\n}\n", "E0748", Pos{2, 13}},
		{"fn main() {\n    let _ = \"abc;\n}\n", "E0765", Pos{2, 13}},
		{"fn main() {\n    let _ = b\"abc;\n}\n", "E0766", Pos{2, 14}},
		{"fn main() {\n    let _ = '\U0001F980abc;\n}\n", "E0762", Pos{2, 13}},
		{"fn main() {\n    let _ = b'ab;\n}\n", "E0763", Pos{2, 14}},
		{"fn main() {}\n/* open\n", "E0758", Pos{2, 1}},
		{"fn main() {}\n/** open\n", "E0758", Pos{2, 1}},
		{"fn main() {\n    let _ = 0b;\n}\n", "E0768", Pos{2, 13}},
		{"fn main() {\n    let _ = 1..=;\n}\n", "E0586", Pos{2, 14}},
		{"fn main() {\n    let _: &Copy + 'static;\n}\n", "E0178", Pos{2, 12}},
		{"fn main() {\n    let _: typeof(1) = 1;\n}\n", "E0516", Pos{2, 12}},
	}
	for _, c := range cases {
		_, err := ParseFile("t.rs", c.src, Edition2021)
		se, ok := err.(*Error)
		if !ok || se.Code != c.code || se.Pos != c.pos {
			t.Errorf("%q: got %#v, want %s at %v", c.src, err, c.code, c.pos)
		}
	}
	if _, err := ParseFile("t.rs", "async fn f() {}\n", Edition2015); err == nil || err.(*Error).Code != "E0670" {
		t.Errorf("2015 async fn: got %#v, want E0670", err)
	}
	// A documented item after a doc comment is fine.
	if _, err := ParseFile("t.rs", "struct S {\n    /// doc\n    a: u8,\n}\n/// doc\nfn f() {}\n", Edition2021); err != nil {
		t.Errorf("documented items: %v", err)
	}
}

// TestParseRecovery checks that recovery skips only the erroneous
// statement or item and keeps parsing after it, as rustc does.
func TestParseRecovery(t *testing.T) {
	src := "fn broken() {\n    let x = (1, 2).;\n    let y = 1;\n}\nimpl S { Y }\nfn main() {\n    let _: usize = \"\";\n}\n"
	f, errs, err := ParseFileRecover("t.rs", src, Edition2021)
	if err != nil {
		t.Fatalf("unrecoverable: %v", err)
	}
	if len(errs) != 2 || errs[0].Pos != (Pos{2, 20}) || errs[1].Pos != (Pos{5, 10}) {
		t.Fatalf("errors: %v", errs)
	}
	if len(f.Items) != 3 {
		t.Fatalf("%d items kept, want broken, impl S, and main", len(f.Items))
	}
	if imp, ok := f.Items[1].(*ImplItem); !ok || len(imp.Items) != 0 {
		t.Errorf("impl S keeps %T with %d items, want empty ImplItem", f.Items[1], len(imp.Items))
	}
	if body := f.Items[0].(*FnItem).Body; len(body.Stmts) != 1 {
		t.Errorf("broken keeps %d statements, want the one after the error", len(body.Stmts))
	}
	// A stray `#` in expression position is an error, not a hang.
	if _, errs, err := ParseFileRecover("t.rs", "fn f() { ### }\nfn main() {}\n", Edition2021); err != nil || len(errs) != 1 {
		t.Errorf("`###`: errs %v, err %v", errs, err)
	}
	// An unknown character is reported and read as its ASCII lookalike.
	f, errs, err = ParseFileRecover("t.rs", "fn main() {\n    let x = 1\u037e\n    let _y = x;\n}\n", Edition2021)
	if err != nil || len(errs) != 1 || errs[0].Pos != (Pos{2, 14}) {
		t.Fatalf("homoglyph: errs %v, err %v", errs, err)
	}
	if body := f.Items[0].(*FnItem).Body; len(body.Stmts) != 2 {
		t.Errorf("homoglyph: %d statements, want 2", len(body.Stmts))
	}
}
