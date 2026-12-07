package interp

import (
	"bytes"
	"strings"
	"testing"

	"github.com/TechDufus/go-rust/syntax"
)

func TestPartialMoveReinitInSameStmt(t *testing.T) {
	// Reproduces shlex-1.3.0 Quoter::allow_nul: moving a non-Copy field on the
	// RHS and immediately reinitializing that field on the LHS must not leave
	// the parent struct partially moved.
	validSrc := `
struct Inner {
    items: Vec<u8>,
    allow: bool,
}
impl Inner {
    fn allow_nul(mut self, allow: bool) -> Self {
        self.allow = allow;
        self
    }
}
struct Quoter {
    inner: Inner,
}
impl Quoter {
    fn allow_nul(mut self, allow: bool) -> Self {
        self.inner = self.inner.allow_nul(allow);
        self
    }
}
fn main() {
    let mut q = Quoter { inner: Inner { items: vec![1, 2], allow: false } };
    q = q.allow_nul(true);
    println!("{} {}", q.inner.allow, q.inner.items.len());
}
`
	var out, errOut bytes.Buffer
	if code := Check("reinit_ok.rs", validSrc, syntax.Edition2021, &errOut); code != 0 {
		t.Fatalf("Check failed (code %d):\n%s", code, errOut.String())
	}
	if code := Run("reinit_ok.rs", validSrc, syntax.Edition2021, nil, nil, &out, &errOut); code != 0 {
		t.Fatalf("Run failed (code %d):\n%s", code, errOut.String())
	}
	if got := out.String(); got != "true 2\n" {
		t.Fatalf("stdout = %q, want %q", got, "true 2\n")
	}

	// Still reject when the field is moved without reinitializing it.
	invalidSrc := `
struct Inner(Vec<u8>);
struct Outer { inner: Inner }
fn take(x: Inner) -> Inner { x }
fn bad(o: Outer) -> Outer {
    let _ = take(o.inner);
    o
}
fn main() {}
`
	errOut.Reset()
	if code := Check("reinit_bad.rs", invalidSrc, syntax.Edition2021, &errOut); code == 0 || !strings.Contains(errOut.String(), "E0382") {
		t.Fatalf("expected E0382, got code=%d:\n%s", code, errOut.String())
	}
}

func TestBorrowLivenessWithInnerShadow(t *testing.T) {
	// Reproduces RazrFalcon/pico-args opt_value_from_os_str_impl: an immutable
	// borrow `value` is dead after `f(value)` even though the `Ok(value)` arm
	// binds a new variable with the same name and mentions it after mutating.
	validSrc := `
struct Args(Vec<String>);
impl Args {
    fn take_after(&mut self, idx: usize, f: fn(&str) -> Result<usize, ()>) -> Result<Option<usize>, ()> {
        let value = match self.0.get(idx + 1) {
            Some(v) => v,
            None => return Ok(None),
        };
        match f(value.as_str()) {
            Ok(value) => {
                self.0.remove(idx);
                self.0.remove(idx);
                Ok(Some(value))
            }
            Err(()) => Err(()),
        }
    }
}
fn parse_len(s: &str) -> Result<usize, ()> { Ok(s.len()) }
fn main() {
    let mut a = Args(vec!["--k".to_string(), "hello".to_string()]);
    println!("{:?} {}", a.take_after(0, parse_len), a.0.len());
}
`
	var out, errOut bytes.Buffer
	if code := Check("shadow_ok.rs", validSrc, syntax.Edition2021, &errOut); code != 0 {
		t.Fatalf("Check failed (code %d):\n%s", code, errOut.String())
	}
	if code := Run("shadow_ok.rs", validSrc, syntax.Edition2021, nil, nil, &out, &errOut); code != 0 {
		t.Fatalf("Run failed (code %d):\n%s", code, errOut.String())
	}
	if got := out.String(); got != "Ok(Some(5)) 0\n" {
		t.Fatalf("stdout = %q, want %q", got, "Ok(Some(5)) 0\n")
	}

	// Still reject E0502 when the outer `value` IS used after the inner shadowed scope.
	invalidSrc := `
fn parse_len(s: &str) -> Result<usize, ()> { Ok(s.len()) }
fn bad(v: &mut Vec<String>) -> usize {
    let value = &v[0];
    match parse_len(value.as_str()) {
        Ok(value) => {
            v.remove(0);
            let _ = value;
        }
        Err(()) => {}
    }
    value.len()
}
fn main() {}
`
	errOut.Reset()
	if code := Check("shadow_bad.rs", invalidSrc, syntax.Edition2021, &errOut); code == 0 || !strings.Contains(errOut.String(), "E0502") {
		t.Fatalf("expected E0502, got code=%d:\n%s", code, errOut.String())
	}
}

func TestOsStringMethodsGating(t *testing.T) {
	// Crates using std::ffi::{OsStr, OsString} / OsStringExt may call
	// OsString/OsStr methods even though gorust aliases them to String/str.
	osSrc := `
use std::ffi::{OsStr, OsString};
use std::os::unix::ffi::OsStringExt;

pub fn check_os(v: Vec<u8>, s: &OsStr) -> Option<&str> {
    let os = OsString::from_vec(v);
    let _ = os.as_os_str();
    let _ = os.to_str();
    let _ = os.to_string_lossy();
    s.to_str()
}
`
	var errOut bytes.Buffer
	if code := CheckCrateType("os_ok.rs", osSrc, syntax.Edition2021, "lib", &errOut); code != 0 {
		t.Fatalf("CheckCrateType failed (code %d):\n%s", code, errOut.String())
	}

	// Plain crates not using OsString/OsStr/Path/args_os must still reject
	// OsString/OsStr-only methods on String/str with E0599.
	plainSrc := `
fn main() {
    let s = String::new();
    let _ = s.to_str();
    let _ = "hi".to_str();
    let _ = String::from_vec(vec![]);
}
`
	errOut.Reset()
	if code := Check("os_plain_bad.rs", plainSrc, syntax.Edition2021, &errOut); code == 0 || !strings.Contains(errOut.String(), "E0599") {
		t.Fatalf("expected E0599 on plain String/str, got code=%d:\n%s", code, errOut.String())
	}
}

func TestDerivedPartialEqWithCrossTypeImplAndDisplayForward(t *testing.T) {
	// Reproduces anstyle-1.0.14:
	// 1. Style derives PartialEq<Style> and manually implements PartialEq<Effects>
	//    via `*self == Self::from(*other)` — `s == Style::new()` and `s != Style::new()`
	//    must dispatch to derived PartialEq<Style>, not recurse into PartialEq<Effects>.
	// 2. Inside `impl Display for Style`, `self.render_reset().fmt(f)` on `&str`
	//    must format with Display, not Debug.
	src := `
use core::fmt;

#[derive(Copy, Clone, Default, Debug, PartialEq, Eq)]
struct Effects(u16);

#[derive(Copy, Clone, Default, Debug, PartialEq, Eq)]
struct Style {
    effects: Effects,
}

impl Style {
    const fn new() -> Self {
        Self { effects: Effects(0) }
    }
    const fn bold(mut self) -> Self {
        self.effects = Effects(self.effects.0 | 1);
        self
    }
    fn render_reset(self) -> impl fmt::Display + Copy {
        if self != Self::new() {
            "[RESET]"
        } else {
            ""
        }
    }
}

impl From<Effects> for Style {
    fn from(effects: Effects) -> Self {
        Self { effects }
    }
}

impl PartialEq<Effects> for Style {
    fn eq(&self, other: &Effects) -> bool {
        let other = Self::from(*other);
        *self == other
    }
}

impl fmt::Display for Style {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        if f.alternate() {
            self.render_reset().fmt(f)
        } else {
            write!(f, "[S:{}]", self.effects.0)
        }
    }
}

fn main() {
    let s = Style::new().bold();
    let e = Style::new();
    println!("{s}hello{s:#} eq_self={} ne_empty={} eq_eff={} ne_eff={}",
        s == s,
        s != e,
        s == Effects(1),
        s != Effects(2),
    );
}
`
	var out, errOut bytes.Buffer
	if code := Check("anstyle_like.rs", src, syntax.Edition2021, &errOut); code != 0 {
		t.Fatalf("Check failed (code %d):\n%s", code, errOut.String())
	}
	if code := Run("anstyle_like.rs", src, syntax.Edition2021, nil, nil, &out, &errOut); code != 0 {
		t.Fatalf("Run failed (code %d):\n%s", code, errOut.String())
	}
	want := "[S:1]hello[RESET] eq_self=true ne_empty=true eq_eff=true ne_eff=true\n"
	if got := out.String(); got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}
