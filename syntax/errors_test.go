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
	}
	for _, src := range good {
		if _, err := ParseFile("t.rs", src, Edition2021); err != nil {
			t.Errorf("%q: %v", src, err)
		}
	}
	if _, err := ParseFile("t.rs", "fn main() { let async = 1; }", Edition2015); err != nil {
		t.Errorf("2015 `async` binding: %v", err)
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
	}
	for _, c := range cases {
		_, err := ParseFile("t.rs", c.src, Edition2021)
		se, ok := err.(*Error)
		if !ok || se.Code != c.code || se.Pos != c.pos {
			t.Errorf("%q: got %#v, want %s at %v", c.src, err, c.code, c.pos)
		}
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
	if len(f.Items) != 2 {
		t.Fatalf("%d items kept, want broken and main", len(f.Items))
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
