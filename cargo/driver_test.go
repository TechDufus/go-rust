package cargo_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TechDufus/go-rust/cargo"
	cgen "github.com/TechDufus/go-rust/codegen/c"
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExternCrateBuildAndRun(t *testing.T) {
	dir := t.TempDir()
	libPath := filepath.Join(dir, "mathlib.rs")
	mainPath := filepath.Join(dir, "main.rs")
	binPath := filepath.Join(dir, "main_bin")

	writeFile(t, libPath, `
pub struct Vec2 {
    pub x: i32,
    pub y: i32,
}

impl Vec2 {
    pub fn new(x: i32, y: i32) -> Self { Self { x, y } }
    pub fn dot(&self, other: &Self) -> i32 { self.x * other.x + self.y * other.y }
}

pub fn fib(n: u32) -> u64 {
    if n <= 1 { n as u64 } else { fib(n - 1) + fib(n - 2) }
}
`)

	mainSrc := `
use mathlib::{Vec2, fib};

fn main() {
    let a = Vec2::new(3, 4);
    let b = Vec2::new(5, 6);
    println!("dot={} fib={}", a.dot(&b), fib(15));
}
`
	writeFile(t, mainPath, mainSrc)

	ext := []interp.ExternCrateSpec{{Name: "mathlib", Path: libPath}}
	var interpOut, interpErr bytes.Buffer
	if code := interp.RunWithOptions(mainPath, mainSrc, syntax.Edition2021, interp.CheckOptions{Externs: ext}, nil, strings.NewReader(""), &interpOut, &interpErr); code != 0 {
		t.Fatalf("interp failed (%d): %s", code, interpErr.String())
	}

	var buildOut, buildErr bytes.Buffer
	if code := cgen.Build(mainPath, mainSrc, cgen.BuildOptions{
		Edition:  syntax.Edition2021,
		Externs:  ext,
		Optimize: true,
		Output:   binPath,
	}, &buildOut, &buildErr); code != 0 {
		t.Fatalf("cgen.Build failed (%d): %s", code, buildErr.String())
	}

	want := "dot=39 fib=610\n"
	if interpOut.String() != want {
		t.Fatalf("interp got %q, want %q", interpOut.String(), want)
	}
}

func TestCargoWorkspaceBuildRunAndBuildRs(t *testing.T) {
	ws := t.TempDir()

	// Root virtual workspace Cargo.toml
	writeFile(t, filepath.Join(ws, "Cargo.toml"), `
[workspace]
members = ["crates/*"]

[workspace.package]
edition = "2021"
version = "0.2.0"

[workspace.dependencies]
mathlib = { path = "crates/mathlib" }
`)

	// Crate 1: mathlib (with feature flag + #[macro_export])
	writeFile(t, filepath.Join(ws, "crates", "mathlib", "Cargo.toml"), `
[package]
name = "mathlib"
version = "0.1.0"
edition = "2021"

[features]
default = []
bonus = []
`)
	writeFile(t, filepath.Join(ws, "crates", "mathlib", "src", "lib.rs"), `
pub trait Measure {
    fn score(&self) -> i32;
}

pub struct Box2D {
    pub w: i32,
    pub h: i32,
}

impl Measure for Box2D {
    fn score(&self) -> i32 {
        #[cfg(feature = "bonus")]
        { self.w * self.h + 100 }
        #[cfg(not(feature = "bonus"))]
        { self.w * self.h }
    }
}
`)

	// Crate 2: app (depends on workspace mathlib with feature="bonus", has build.rs + src/lib.rs + src/main.rs!)
	writeFile(t, filepath.Join(ws, "crates", "app", "Cargo.toml"), `
[package]
name = "app"
version = "0.2.0"
edition = "2021"

[dependencies]
mathlib = { workspace = true, features = ["bonus"] }
`)
	writeFile(t, filepath.Join(ws, "crates", "app", "build.rs"), `
use std::fs;
use std::path::Path;

fn main() {
    let out_dir = std::env::var("OUT_DIR").unwrap();
    let dst = Path::new(&out_dir).join("gen.rs");
    fs::write(&dst, "pub const GENERATED_MAGIC: i32 = 777;\n").unwrap();
    println!("cargo:rustc-cfg=from_build_rs");
    println!("cargo:rustc-env=APP_TAG=gorust_cargo_ok");
}
`)
	writeFile(t, filepath.Join(ws, "crates", "app", "src", "lib.rs"), `
include!(concat!(env!("OUT_DIR"), "/gen.rs"));

pub fn greeting() -> &'static str {
    #[cfg(from_build_rs)]
    { env!("APP_TAG") }
    #[cfg(not(from_build_rs))]
    { "missing" }
}
`)
	writeFile(t, filepath.Join(ws, "crates", "app", "src", "main.rs"), `
use mathlib::{Box2D, Measure};

fn main() {
    let b = Box2D { w: 6, h: 7 };
    let args: Vec<String> = std::env::args().collect();
    let arg1 = if args.len() > 1 { args[1].as_str() } else { "none" };
    println!("score={} magic={} tag={} pkg={} arg={}",
        b.score(), app::GENERATED_MAGIC, app::greeting(), env!("CARGO_PKG_NAME"), arg1);
}
`)

	manifestPath := filepath.Join(ws, "Cargo.toml")

	// 1. gorust cargo check
	var chkOut, chkErr bytes.Buffer
	if code := cargo.RunCommand("check", []string{"--manifest-path", manifestPath}, strings.NewReader(""), &chkOut, &chkErr); code != 0 {
		t.Fatalf("cargo check failed (%d):\n%s", code, chkErr.String())
	}

	// 2. gorust cargo run --release -- hello_ws
	var runOut, runErr bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", manifestPath, "--release", "--", "hello_ws"}, strings.NewReader(""), &runOut, &runErr); code != 0 {
		t.Fatalf("cargo run failed (%d):\nstdout: %s\nstderr: %s", code, runOut.String(), runErr.String())
	}
	want := "score=142 magic=777 tag=gorust_cargo_ok pkg=app arg=hello_ws\n"
	if runOut.String() != want {
		t.Fatalf("cargo run output:\ngot:  %q\nwant: %q", runOut.String(), want)
	}
}

func TestCargoProcMacroWorkspace(t *testing.T) {
	ws := t.TempDir()

	writeFile(t, filepath.Join(ws, "Cargo.toml"), `
[workspace]
members = ["my_macros", "app"]
`)

	// Crate 1: real proc-macro crate exporting derive, attribute, and function-like macros!
	writeFile(t, filepath.Join(ws, "my_macros", "Cargo.toml"), `
[package]
name = "my_macros"
version = "0.1.0"
edition = "2021"

[lib]
proc-macro = true
`)
	writeFile(t, filepath.Join(ws, "my_macros", "src", "lib.rs"), `
extern crate proc_macro;
use proc_macro::{TokenStream, TokenTree};

#[proc_macro_derive(Describe, attributes(desc))]
pub fn derive_describe(input: TokenStream) -> TokenStream {
    let mut name = String::new();
    let mut desc_text = String::from("\"default\"");
    let mut after_struct = false;
    let mut tokens: Vec<TokenTree> = Vec::new();
    for tt in input {
        tokens.push(tt);
    }
    let mut i = 0usize;
    while i < tokens.len() {
        let s = tokens[i].to_string();
        if s == "#" && i + 1 < tokens.len() {
            if let TokenTree::Group(g) = &tokens[i + 1] {
                let inner_str = g.stream().to_string();
                if inner_str.starts_with("desc") {
                    for sub in g.stream() {
                        if let TokenTree::Group(ig) = sub {
                            desc_text = ig.stream().to_string();
                        }
                    }
                }
            }
        }
        if after_struct {
            name = s;
            break;
        }
        if s == "struct" || s == "enum" {
            after_struct = true;
        }
        i += 1;
    }
    let code = format!(
        "impl Describe for {} {{ fn describe() -> &'static str {{ {} }} fn type_tag() -> &'static str {{ \"{}\" }} }}",
        name, desc_text, name
    );
    code.parse().unwrap()
}

#[proc_macro_attribute]
pub fn add_offset(attr: TokenStream, item: TokenStream) -> TokenStream {
    let offset = attr.to_string();
    let raw = item.to_string();
    let mut fn_name = String::new();
    let mut after_fn = false;
    for tt in TokenStream::from_raw(raw.clone()) {
        let s = tt.to_string();
        if after_fn {
            fn_name = s;
            break;
        }
        if s == "fn" {
            after_fn = true;
        }
    }
    let inner_name = format!("__inner_{}", fn_name);
    let renamed = raw.replace(&format!("fn {}", fn_name), &format!("fn {}", inner_name));
    let code = format!(
        "{}\nfn {}() -> i32 {{ {}() + ({}) }}",
        renamed, fn_name, inner_name, offset
    );
    code.parse().unwrap()
}

#[proc_macro]
pub fn make_const(input: TokenStream) -> TokenStream {
    let mut parts: Vec<String> = Vec::new();
    for tt in input {
        let s = tt.to_string();
        if s != "=" {
            parts.push(s);
        }
    }
    let code = format!("const {}: i32 = {};", parts[0], parts[1]);
    code.parse().unwrap()
}

#[proc_macro]
pub fn double_expr(input: TokenStream) -> TokenStream {
    format!("(({}) * 2)", input.to_string()).parse().unwrap()
}
`)

	// Crate 2: app using all 3 proc-macro kinds!
	writeFile(t, filepath.Join(ws, "app", "Cargo.toml"), `
[package]
name = "app"
version = "0.1.0"
edition = "2021"

[dependencies]
my_macros = { path = "../my_macros" }
`)
	writeFile(t, filepath.Join(ws, "app", "src", "main.rs"), `
use my_macros::{Describe, add_offset, make_const, double_expr};

trait Describe {
    fn describe() -> &'static str;
    fn type_tag() -> &'static str;
}

#[derive(Describe)]
#[desc("a shiny widget")]
struct Widget {
    id: i32,
}

#[add_offset(10)]
fn compute_base() -> i32 {
    32
}

make_const!(MAGIC = 99);

fn main() {
    let w = Widget { id: 7 };
    println!("tag={} desc={} id={} offset={} magic={} dbl={}",
        Widget::type_tag(),
        Widget::describe(),
        w.id,
        compute_base(),
        MAGIC,
        double_expr!(21));
}
`)

	manifestPath := filepath.Join(ws, "Cargo.toml")
	var outBuf, errBuf bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", manifestPath, "-p", "app"}, strings.NewReader(""), &outBuf, &errBuf); code != 0 {
		t.Fatalf("proc-macro cargo run failed (%d):\nstdout: %s\nstderr: %s", code, outBuf.String(), errBuf.String())
	}
	want := "tag=Widget desc=a shiny widget id=7 offset=42 magic=99 dbl=42\n"
	if outBuf.String() != want {
		t.Fatalf("proc-macro output:\ngot:  %q\nwant: %q", outBuf.String(), want)
	}
}

// An attribute macro reached through a re-export (`#[facade::strip]`, as
// `#[zerovec::make_ule]`) receives the item's later attributes as input:
// `#[facade::helper(..)]` names nothing in `facade` and must not be judged.
func TestCargoReexportedAttrMacroConsumesHelperAttr(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "Cargo.toml"), `
[workspace]
members = ["strip_mac", "facade", "app"]
`)
	writeFile(t, filepath.Join(ws, "strip_mac", "Cargo.toml"), `
[package]
name = "strip_mac"
version = "0.1.0"
edition = "2021"

[lib]
proc-macro = true
`)
	writeFile(t, filepath.Join(ws, "strip_mac", "src", "lib.rs"), `
extern crate proc_macro;
use proc_macro::{TokenStream, TokenTree};

#[proc_macro_attribute]
pub fn strip(_attr: TokenStream, input: TokenStream) -> TokenStream {
    let toks: Vec<TokenTree> = input.into_iter().collect();
    let mut out = Vec::new();
    let mut i = 0;
    while i < toks.len() {
        if let TokenTree::Punct(p) = &toks[i] {
            if p.as_char() == '#' && i + 1 < toks.len() {
                if let TokenTree::Group(g) = &toks[i + 1] {
                    if g.to_string().contains("helper") {
                        i += 2;
                        continue;
                    }
                }
            }
        }
        out.push(toks[i].clone());
        i += 1;
    }
    out.into_iter().collect()
}
`)
	writeFile(t, filepath.Join(ws, "facade", "Cargo.toml"), `
[package]
name = "facade"
version = "0.1.0"
edition = "2021"

[dependencies]
strip_mac = { path = "../strip_mac" }
`)
	writeFile(t, filepath.Join(ws, "facade", "src", "lib.rs"), `
pub use strip_mac::strip;
pub fn tag() -> u8 { 7 }
`)
	writeFile(t, filepath.Join(ws, "app", "Cargo.toml"), `
[package]
name = "app"
version = "0.1.0"
edition = "2021"

[dependencies]
facade = { path = "../facade" }
`)
	writeFile(t, filepath.Join(ws, "app", "src", "main.rs"), `
#[facade::strip]
#[derive(Debug)]
#[facade::helper(Debug)]
struct S(u8);

fn main() {
    println!("{:?} {}", S(5), facade::tag());
}
`)
	var outBuf, errBuf bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", filepath.Join(ws, "Cargo.toml"), "-p", "app"}, strings.NewReader(""), &outBuf, &errBuf); code != 0 {
		t.Fatalf("cargo run failed (%d):\nstdout: %s\nstderr: %s", code, outBuf.String(), errBuf.String())
	}
	if want := "S(5) 7\n"; outBuf.String() != want {
		t.Fatalf("output:\ngot:  %q\nwant: %q", outBuf.String(), want)
	}
}

// A `$bind:pat` fragment forwarded to a function-like proc macro in pattern
// position (tokio's select! calling select_priv_clean_pattern!) reaches the
// macro as the fragment's tokens, not as nothing.
func TestCargoProcMacroReceivesFragmentTokens(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "Cargo.toml"), `
[workspace]
members = ["mac", "app"]
`)
	writeFile(t, filepath.Join(ws, "mac", "Cargo.toml"), `
[package]
name = "mac"
version = "0.1.0"
edition = "2021"

[lib]
proc-macro = true
`)
	writeFile(t, filepath.Join(ws, "mac", "src", "lib.rs"), `
extern crate proc_macro;
use proc_macro::TokenStream;

#[proc_macro]
pub fn clean(input: TokenStream) -> TokenStream {
    input
}

#[proc_macro]
pub fn count_group(input: TokenStream) -> TokenStream {
    let n = match input.into_iter().next() {
        Some(proc_macro::TokenTree::Group(g)) => g.stream().into_iter().count(),
        _ => 999,
    };
    format!("{}usize", n).parse().unwrap()
}
`)
	writeFile(t, filepath.Join(ws, "app", "Cargo.toml"), `
[package]
name = "app"
version = "0.1.0"
edition = "2021"

[dependencies]
mac = { path = "../mac" }
`)
	writeFile(t, filepath.Join(ws, "app", "src", "main.rs"), `
#[doc(hidden)]
pub use mac::{clean, count_group};

macro_rules! cnt {
    ($($s:tt)*) => { $crate::count_group!(($($s)*)) };
}

macro_rules! sel {
    ($bind:pat = $e:expr => $body:expr) => {{
        let out = $e;
        #[allow(unused_variables)]
        match &out {
            $crate::clean!($bind) => {}
            _ => println!("no match"),
        }
        match out {
            $bind => $body,
            #[allow(unreachable_patterns)]
            _ => -1,
        }
    }};
}

fn main() {
    let v = sel!(Some(x) = Some(4) => x * 2);
    println!("{}", v);
    let w = sel!(Some(x) = None::<i32> => x);
    println!("{}", w);
    println!("{} {}", cnt!(_ _ _), count_group!((a b)));
}
`)
	want := "8\nno match\n-1\n3 2\n"
	var outBuf, errBuf bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", filepath.Join(ws, "Cargo.toml"), "-p", "app"}, strings.NewReader(""), &outBuf, &errBuf); code != 0 {
		t.Fatalf("cargo run failed (%d):\nstdout: %s\nstderr: %s", code, outBuf.String(), errBuf.String())
	}
	if outBuf.String() != want {
		t.Fatalf("output:\ngot:  %q\nwant: %q", outBuf.String(), want)
	}
}

func TestCargoRealCStaticLibFFI(t *testing.T) {
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("cc not found")
	}
	if _, err := exec.LookPath("ar"); err != nil {
		t.Skip("ar not found")
	}
	dir := t.TempDir()
	cLibDir := filepath.Join(dir, "clib")
	writeFile(t, filepath.Join(cLibDir, "myffi.c"), `
#include <stdint.h>
int32_t c_fma(int32_t a, int32_t b, int32_t c) {
    return a * b + c;
}
uint32_t c_xor_sum(const uint8_t *ptr, uint64_t len) {
    uint32_t acc = 0;
    for (uint64_t i = 0; i < len; i++) {
        acc = (acc * 31u) ^ (uint32_t)ptr[i];
    }
    return acc;
}
`)
	objPath := filepath.Join(cLibDir, "myffi.o")
	arcPath := filepath.Join(cLibDir, "libmyffi.a")
	if out, err := exec.Command("cc", "-O2", "-c", filepath.Join(cLibDir, "myffi.c"), "-o", objPath).CombinedOutput(); err != nil {
		t.Fatalf("cc -c failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command("ar", "rcs", arcPath, objPath).CombinedOutput(); err != nil {
		t.Fatalf("ar rcs failed: %v\n%s", err, string(out))
	}

	writeFile(t, filepath.Join(dir, "Cargo.toml"), `
[package]
name = "ffi_app"
version = "0.1.0"
edition = "2021"
`)
	writeFile(t, filepath.Join(dir, "build.rs"), `
fn main() {
    let dir = std::env::var("CARGO_MANIFEST_DIR").unwrap();
    println!("cargo:rustc-link-search=native={}/clib", dir);
    println!("cargo:rustc-link-lib=static=myffi");
}
`)
	writeFile(t, filepath.Join(dir, "src", "main.rs"), `
extern "C" {
    fn c_fma(a: i32, b: i32, c: i32) -> i32;
    fn c_xor_sum(ptr: *const u8, len: u64) -> u32;
}

fn main() {
    let data = b"hello C FFI";
    let (r1, r2) = unsafe {
        (c_fma(6, 7, 100), c_xor_sum(data.as_ptr(), data.len() as u64))
    };
    println!("fma={} hash={:#x}", r1, r2);
}
`)

	var outBuf, errBuf bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", filepath.Join(dir, "Cargo.toml"), "--release"}, strings.NewReader(""), &outBuf, &errBuf); code != 0 {
		t.Fatalf("C FFI cargo run failed (%d):\nstdout: %s\nstderr: %s", code, outBuf.String(), errBuf.String())
	}
	// Compute expected hash independently
	var acc uint32
	for _, b := range []byte("hello C FFI") {
		acc = (acc * 31) ^ uint32(b)
	}
	want := "fma=142 hash=0x" + strings.ToLower(strings.TrimPrefix(
		func() string {
			const hex = "0123456789abcdef"
			var b [8]byte
			for i := 7; i >= 0; i-- {
				b[i] = hex[acc&0xf]
				acc >>= 4
			}
			return strings.TrimLeft(string(b[:]), "0")
		}(), "")) + "\n"
	if outBuf.String() != want {
		t.Fatalf("C FFI output:\ngot:  %q\nwant: %q", outBuf.String(), want)
	}
}

func TestCargoWave6FeaturesAndBuildDeps(t *testing.T) {
	dir := t.TempDir()

	// Build-dependency crate used by lib's build.rs
	bdepDir := filepath.Join(dir, "bhelper")
	writeFile(t, filepath.Join(bdepDir, "Cargo.toml"), `
[package]
name = "bhelper"
version = "0.1.0"
edition = "2021"
`)
	writeFile(t, filepath.Join(bdepDir, "src", "lib.rs"), `
pub fn emit_magic(ver_minor: &str) {
    println!("cargo:rustc-cfg=magic_enabled");
    println!("cargo:rustc-env=MAGIC_VAL=v{}", ver_minor);
}
`)

	// Library crate with [build-dependencies], dep:feature propagation, local_inner_macros
	libDir := filepath.Join(dir, "mylib")
	writeFile(t, filepath.Join(libDir, "Cargo.toml"), `
[package]
name = "mylib"
version = "2.7.3"
edition = "2021"

[features]
default = []
extra = []

[build-dependencies]
bhelper = { path = "../bhelper" }
`)
	writeFile(t, filepath.Join(libDir, "build.rs"), `
fn main() {
    let minor = std::env::var("CARGO_PKG_VERSION_MINOR").unwrap();
    bhelper::emit_magic(&minor);
}
`)
	writeFile(t, filepath.Join(libDir, "src", "lib.rs"), `
#[macro_export]
macro_rules! inner_val {
    () => { 77i32 };
}

#[macro_export(local_inner_macros)]
macro_rules! outer_val {
    () => { inner_val!() + 1 };
}

pub fn info() -> (&'static str, bool, i32) {
    let has_extra = cfg!(feature = "extra");
    let has_magic = cfg!(magic_enabled);
    let n = if has_magic { 1 } else { 0 };
    (env!("MAGIC_VAL"), has_extra, n)
}
`)

	// App crate enabling `mylib/extra` via Cargo feature propagation
	appDir := filepath.Join(dir, "app")
	writeFile(t, filepath.Join(appDir, "Cargo.toml"), `
[package]
name = "app"
version = "0.1.0"
edition = "2021"

[features]
default = ["mylib/extra"]

[dependencies]
mylib = { path = "../mylib" }
`)
	writeFile(t, filepath.Join(appDir, "src", "main.rs"), `
fn main() {
    let (mv, ex, mg) = mylib::info();
    let v = mylib::outer_val!();
    println!("mv={} extra={} magic={} mac={}", mv, ex, mg, v);
}
`)

	var outBuf, errBuf bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", filepath.Join(appDir, "Cargo.toml")}, strings.NewReader(""), &outBuf, &errBuf); code != 0 {
		t.Fatalf("wave6 cargo run failed (%d):\nstdout: %s\nstderr: %s", code, outBuf.String(), errBuf.String())
	}
	want := "mv=v7 extra=true magic=1 mac=78\n"
	if outBuf.String() != want {
		t.Fatalf("wave6 cargo output:\ngot:  %q\nwant: %q", outBuf.String(), want)
	}
}

// A crate reached first through a dependent with `default-features = false`
// and then directly with defaults gets its default features (cargo unifies
// features across dependents; regex-automata's `dfa` under regex + a direct
// dependency).
func TestCargoDefaultFeaturesUnifyAcrossDependents(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "zlib", "Cargo.toml"), `
[package]
name = "zlib"
version = "0.1.0"
edition = "2021"

[features]
default = ["fancy"]
fancy = []
`)
	writeFile(t, filepath.Join(dir, "zlib", "src", "lib.rs"), `
pub fn fancy() -> bool {
    cfg!(feature = "fancy")
}
`)
	writeFile(t, filepath.Join(dir, "aaa", "Cargo.toml"), `
[package]
name = "aaa"
version = "0.1.0"
edition = "2021"

[dependencies]
zlib = { path = "../zlib", default-features = false }
`)
	writeFile(t, filepath.Join(dir, "aaa", "src", "lib.rs"), `
pub fn via() -> bool {
    zlib::fancy()
}
`)
	appDir := filepath.Join(dir, "app")
	writeFile(t, filepath.Join(appDir, "Cargo.toml"), `
[package]
name = "app"
version = "0.1.0"
edition = "2021"

[dependencies]
aaa = { path = "../aaa" }
zlib = { path = "../zlib" }
`)
	writeFile(t, filepath.Join(appDir, "src", "main.rs"), `
fn main() {
    println!("{} {}", aaa::via(), zlib::fancy());
}
`)
	var outBuf, errBuf bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", filepath.Join(appDir, "Cargo.toml")}, strings.NewReader(""), &outBuf, &errBuf); code != 0 {
		t.Fatalf("cargo run failed (%d):\nstdout: %s\nstderr: %s", code, outBuf.String(), errBuf.String())
	}
	if want := "true true\n"; outBuf.String() != want {
		t.Fatalf("got %q, want %q", outBuf.String(), want)
	}
}

func TestCargoTargetCfgDeps(t *testing.T) {
	dir := t.TempDir()

	// Helper crate only active on unix/windows target cfg
	unixDepDir := filepath.Join(dir, "unixdep")
	writeFile(t, filepath.Join(unixDepDir, "Cargo.toml"), `
[package]
name = "unixdep"
version = "0.1.0"
edition = "2021"
`)
	writeFile(t, filepath.Join(unixDepDir, "src", "lib.rs"), `
pub fn tag() -> &'static str { "unix_dep_ok" }
`)

	appDir := filepath.Join(dir, "app")
	writeFile(t, filepath.Join(appDir, "Cargo.toml"), `
[package]
name = "app"
version = "0.1.0"
edition = "2021"

[target.'cfg(unix)'.dependencies]
unixdep = { path = "../unixdep" }

[target.'cfg(target_os = "nonexistent_os")'.dependencies]
missing_dep = { path = "../does_not_exist" }
`)
	writeFile(t, filepath.Join(appDir, "src", "main.rs"), `
fn main() {
    #[cfg(unix)]
    println!("{}", unixdep::tag());
    #[cfg(not(unix))]
    println!("non_unix");
}
`)

	var outBuf, errBuf bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", filepath.Join(appDir, "Cargo.toml")}, strings.NewReader(""), &outBuf, &errBuf); code != 0 {
		t.Fatalf("target cfg deps cargo run failed (%d):\nstdout: %s\nstderr: %s", code, outBuf.String(), errBuf.String())
	}
	want := "unix_dep_ok\n"
	if outBuf.String() != want {
		t.Fatalf("target cfg deps output:\ngot:  %q\nwant: %q", outBuf.String(), want)
	}
}

func TestCargoWave8ProcMacroConstBlockAndGlobReexport(t *testing.T) {
	ws := t.TempDir()

	writeFile(t, filepath.Join(ws, "Cargo.toml"), `
[workspace]
members = ["pm_impl", "wrapper", "app"]
`)

	// Proc-macro crate with sibling module, CARGO_PKG_VERSION_*, and const _: () = { impl ... } output
	writeFile(t, filepath.Join(ws, "pm_impl", "Cargo.toml"), `
[package]
name = "pm_impl"
version = "2.3.4"
edition = "2021"

[lib]
proc-macro = true
`)
	writeFile(t, filepath.Join(ws, "pm_impl", "src", "helper.rs"), `
pub fn pkg_tag() -> &'static str {
    concat!(env!("CARGO_PKG_NAME"), "@", env!("CARGO_PKG_VERSION_MAJOR"), ".", env!("CARGO_PKG_VERSION_MINOR"), ".", env!("CARGO_PKG_VERSION_PATCH"))
}
`)
	writeFile(t, filepath.Join(ws, "pm_impl", "src", "lib.rs"), `
extern crate proc_macro;
mod helper;
use proc_macro::{TokenStream, TokenTree};

#[proc_macro_derive(Label)]
pub fn derive_label(input: TokenStream) -> TokenStream {
    let mut name = String::new();
    let mut after_struct = false;
    for tt in input {
        let s = tt.to_string();
        if after_struct {
            name = s;
            break;
        }
        if s == "struct" {
            after_struct = true;
        }
    }
    let code = format!(
        "const _: () = {{ impl wrapper::Label for {} {{ fn label(&self) -> &'static str {{ \"{}:{}\" }} }} }};",
        name, helper::pkg_tag(), name
    );
    code.parse().unwrap()
}
`)

	// Wrapper library crate that glob-reexports pm_impl::* (like thiserror -> thiserror-impl)
	writeFile(t, filepath.Join(ws, "wrapper", "Cargo.toml"), `
[package]
name = "wrapper"
version = "0.1.0"
edition = "2021"

[dependencies]
pm_impl = { path = "../pm_impl" }
`)
	writeFile(t, filepath.Join(ws, "wrapper", "src", "lib.rs"), `
pub use pm_impl::*;

pub trait Label {
    fn label(&self) -> &'static str;
}
`)

	// App crate using `#[derive(wrapper::Label)]`
	writeFile(t, filepath.Join(ws, "app", "Cargo.toml"), `
[package]
name = "app"
version = "0.1.0"
edition = "2021"

[dependencies]
wrapper = { path = "../wrapper" }
`)
	writeFile(t, filepath.Join(ws, "app", "src", "main.rs"), `
use wrapper::Label;

#[derive(Label)]
struct Widget;

fn main() {
    let w = Widget;
    println!("label={}", w.label());
}
`)

	var outBuf, errBuf bytes.Buffer
	if code := cargo.RunCommand("run", []string{"--manifest-path", filepath.Join(ws, "app", "Cargo.toml")}, strings.NewReader(""), &outBuf, &errBuf); code != 0 {
		t.Fatalf("wave8 proc-macro cargo run failed (%d):\nstdout: %s\nstderr: %s", code, outBuf.String(), errBuf.String())
	}
	want := "label=pm_impl@2.3.4:Widget\n"
	if outBuf.String() != want {
		t.Fatalf("wave8 proc-macro output:\ngot:  %q\nwant: %q", outBuf.String(), want)
	}
}

// A dependency's `instrument!(..)` statement expands to
// `#[cfg(feature = "off")] { .. }`. The let-hint scan of `let slots = &mut [];`
// expands the macro in expression position first, which loses the `#[cfg]`;
// the statement expansion must still drop the disabled block.
func TestExternCrateCfgBlockInStmtMacro(t *testing.T) {
	dir := t.TempDir()
	libPath := filepath.Join(dir, "vm.rs")
	mainPath := filepath.Join(dir, "main.rs")
	binPath := filepath.Join(dir, "main_bin")

	writeFile(t, libPath, `
macro_rules! instrument {
    ($fun:expr) => {
        #[cfg(feature = "off")]
        {
            let fun: &mut dyn FnMut(&str) = &mut $fun;
            fun("x");
        }
    };
}

pub struct Vm {
    pub nfa: u32,
}

impl Vm {
    pub fn run(&self, n: u32) {
        let mut acc = 0;
        for at in 0..=n {
            acc += at;
        }
        let slots = &mut [];
        instrument!(|s| println!("instrumented {} {}", s, self.nfa));
        fill(slots);
        println!("acc {} {}", acc, slots.len());
    }
}

fn fill(s: &mut [usize]) {
    for x in s.iter_mut() {
        *x = 1;
    }
}
`)

	mainSrc := `
fn main() {
    vm::Vm { nfa: 7 }.run(3);
}
`
	writeFile(t, mainPath, mainSrc)

	ext := []interp.ExternCrateSpec{{Name: "vm", Path: libPath}}
	var buildOut, buildErr bytes.Buffer
	if code := cgen.Build(mainPath, mainSrc, cgen.BuildOptions{
		Edition: syntax.Edition2021,
		Externs: ext,
		Output:  binPath,
	}, &buildOut, &buildErr); code != 0 {
		t.Fatalf("cgen.Build failed (%d): %s", code, buildErr.String())
	}
	out, err := exec.Command(binPath).Output()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if want := "acc 6 0\n"; string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

// aho-corasick and regex-automata both declare
// `util::prefilter::PrefilterI` and hold it as `Arc<dyn PrefilterI>`: each
// crate's trait object needs its own vtable layout.
func TestExternCratesSameTraitPathDyn(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.rs")
	binPath := filepath.Join(dir, "main_bin")
	writeFile(t, filepath.Join(dir, "acrate.rs"), `
pub mod util {
    pub mod prefilter {
        use std::sync::Arc;
        pub trait PrefilterI {
            fn find_in(&self, hay: &[u8]) -> Option<usize>;
        }
        struct Byte(u8);
        impl PrefilterI for Byte {
            fn find_in(&self, hay: &[u8]) -> Option<usize> {
                hay.iter().position(|&b| b == self.0)
            }
        }
        pub struct Prefilter(Arc<dyn PrefilterI>);
        pub fn new(b: u8) -> Prefilter {
            Prefilter(Arc::new(Byte(b)))
        }
        impl Prefilter {
            pub fn find_in(&self, hay: &[u8]) -> Option<usize> {
                self.0.find_in(hay)
            }
        }
    }
}
`)
	writeFile(t, filepath.Join(dir, "bcrate.rs"), `
pub mod util {
    pub mod prefilter {
        use std::sync::Arc;
        pub trait PrefilterI {
            fn name(&self) -> &'static str;
            fn len(&self) -> usize;
        }
        struct Lit(&'static str);
        impl PrefilterI for Lit {
            fn name(&self) -> &'static str {
                self.0
            }
            fn len(&self) -> usize {
                self.0.len()
            }
        }
        pub struct Prefilter(Arc<dyn PrefilterI>);
        pub fn new(s: &'static str) -> Prefilter {
            Prefilter(Arc::new(Lit(s)))
        }
        impl Prefilter {
            pub fn describe(&self) -> String {
                format!("{}:{}", self.0.name(), self.0.len())
            }
        }
    }
}
`)
	mainSrc := `
fn main() {
    let a = acrate::util::prefilter::new(b'c');
    let b = bcrate::util::prefilter::new("memchr");
    println!("{:?} {}", a.find_in(b"abc"), b.describe());
}
`
	writeFile(t, mainPath, mainSrc)
	ext := []interp.ExternCrateSpec{
		{Name: "acrate", Path: filepath.Join(dir, "acrate.rs")},
		{Name: "bcrate", Path: filepath.Join(dir, "bcrate.rs")},
	}
	var buildOut, buildErr bytes.Buffer
	if code := cgen.Build(mainPath, mainSrc, cgen.BuildOptions{
		Edition: syntax.Edition2021,
		Externs: ext,
		Output:  binPath,
	}, &buildOut, &buildErr); code != 0 {
		t.Fatalf("cgen.Build failed (%d): %s", code, buildErr.String())
	}
	out, err := exec.Command(binPath).Output()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if want := "Some(2) memchr:6\n"; string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}
