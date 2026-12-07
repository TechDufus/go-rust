// Pinned regression tests for Wave 7 wrong-code fixes (with valid look-alikes).

enum E {
    V { x: i32 },
    Tup(i32),
    A,
    B,
}

// E0559: unknown field on enum variant (vs valid variant init).
fn test_e0559() {
    let _ok = E::V { x: 1 };
    let _bad = E::V { y: 1, x: 2 };
}

// E0029: non-char / non-numeric range pattern (vs valid numeric range).
fn test_e0029(s: &str, n: i32) {
    match n {
        0..=10 => {}
        _ => {}
    }
    match s {
        "a"..="z" => {}
        _ => {}
    }
}

// E0594: assigning to immutable captured variable inside a closure (vs E0384 for local inside closure).
fn test_e0594_vs_e0384() {
    let outer = 1;
    let mut f = move || {
        outer = 2;
        let inner = 3;
        inner = 4;
    };
    f();
    let mut ok = 1;
    let mut g = || {
        ok = 2;
    };
    g();
}

// E0317: else-if without trailing else expecting non-unit value (vs valid else).
fn test_e0317(a: bool, b: bool) {
    let _ok = if a { 1 } else if b { 2 } else { 3 };
    let _bad = if a {
        1
    } else if b {
        2
    };
}

// E0590: unlabeled break in while condition (vs labeled break).
fn test_e0590() {
    'ok: while break 'ok {}
    while break {}
}

// E0268: break/continue inside array length of closure param.
fn test_e0268() {
    let _ = |_: [u8; continue]| {};
}

// E0572: return outside function body in const (vs valid return inside closure in const).
const OK_CL: fn() = || {
    return;
};
const BAD_CONST: i32 = { return 1 };

// E0615 vs E0609: raw pointer method vs unknown field.
struct HasRead {
    read: i32,
}
unsafe fn test_e0615(p: *mut HasRead) {
    let _a = p.read;
    let _b = p.missing;
}

// E0728: `.await` outside async fn/block (vs inside async block).
fn test_e0728() {
    let _ok = async {
        async {}.await;
    };
    async {}.await;
}

// E0158: const generic parameter referenced in pattern.
fn test_e0158<const N: usize>(x: usize) {
    let _ok = N;
    match x {
        N => {}
        _ => {}
    }
}

// E0184: Copy + Drop on same struct.
#[derive(Copy, Clone)]
struct CopyDrop;
impl Drop for CopyDrop {
    fn drop(&mut self) {}
}

// E0509: moving non-Copy field out of Drop struct via functional update.
struct DropPair {
    a: String,
    b: String,
}
impl Drop for DropPair {
    fn drop(&mut self) {}
}
fn test_e0509() {
    let p = DropPair { a: String::new(), b: String::new() };
    let _q = DropPair { a: String::new(), ..p };
}

// E0524: two closures requiring unique access to immutable `&mut` referent.
fn take_mut(_: &mut i32) {}
fn test_closure_unique(x: &mut i32) {
    let mut c1 = || take_mut(&mut *x);
    let mut c2 = || take_mut(&mut *x);
    c2();
    c1();
}

// E0170: pattern binding matching enum variant (vs valid qualified / allowed).
#[allow(bindings_with_variant_name)]
fn test_e0170_allowed(e: E) {
    match e {
        A => {}
    }
}
fn test_e0170(e: E) {
    match e {
        A => {}
        _ => {}
    }
}

// E0769: tuple variant written as struct pattern (vs valid tuple pattern).
fn test_e0769(e: E) {
    match e {
        E::Tup(_) => {}
        _ => {}
    }
    match e {
        E::Tup { x: _ } => {}
        _ => {}
    }
}

// E0637: `'_` in generic binder.
struct BadLt<'_>(&'static i32);

// E0582: HRTB lifetime only in output type (vs valid input+output).
fn test_e0582(_ok: Box<dyn for<'a> Fn(&'a i32) -> &'a i32>) {
    let _: Box<dyn for<'c> Fn() -> &'c i32>;
}

// E0128: forward reference in generic param default.
struct BadDefault<A, B = Option<C>, C = ()>(A, B, C);

// E0203: duplicate relaxed Sized bound.
fn test_e0203<T: ?Sized + ?Sized>() {}

// E0366: specialized Drop impl.
struct SpecDrop<T>(T);
impl Drop for SpecDrop<i32> {
    fn drop(&mut self) {}
}

// E0044: foreign item with type parameter.
extern "C" {
    fn bad_foreign<T>();
}

fn main() {}
