package cargo_test

import (
	"bytes"
	"os"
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
