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
