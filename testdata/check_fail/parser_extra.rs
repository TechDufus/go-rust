// Lexer, parser, and AST-validation diagnostics pinned against rustc.
#![allow(unused)]

extern "fictional_abi" fn bad_abi() {}

struct S;
pub impl S {
    fn no_body();
    const C: u8;
}

trait T {
    pub fn bad_vis();
    pub type Assoc;
    pub const K: u8;
}

impl T for S {
    pub fn bad_vis() {}
    type Assoc = u8;
    const K: u8 = 0;
}

enum E {
    pub V,
    W { pub f: u8 },
    X(pub u8),
}

fn bad_fn<const N: usize = 1>(_: impl Sized + use<>) {}
struct BadOrder<T = u8, U>(T, U);
type BadWhere = () where u8: Copy;
const FREE_NO_BODY: u8;
fn free_no_body();

#[cfg(false)]
fn syntax_only() {
    let _: &'let ();
    let r#self = 1;
    let r#_ = 1;
    let _ = "hi"_;
    let _ = c"\0";
    let _ = 0b;
    let _ = 1..=;
    let _: typeof(1) = 1;
    let mut _ = 0;
    let const { 0 } = 0;
    let _ = Some(1);
    let Some(x) = { Some(1) } else { return };
    let true = true && false else { return };
}

fn main() {
    let _ = 1_is;
    let _ = 0X10;
    let _ = (0, 1, 2);
    match (0, 1, 2) {
        (.., _, ..) => {}
    }
    match [0, 1, 2] {
        [.., ..] => {}
    }
    let _ = foo(_, _);
}

fn foo(a: usize, b: usize) -> usize {
    a + b
}
