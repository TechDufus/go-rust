//~ E0562
struct S {
    f: impl Copy,
}
struct T(impl Copy);
const C: impl Copy = 1u8;
static ST: impl Copy = 1u8;
fn p(_: fn(impl Copy)) {}
fn r(_: fn() -> impl Copy) {}
fn b<X: Into<impl Copy>>(_: X) {}
fn w<X>(_: X) where X: Fn(impl Copy) {}
fn ok(x: impl Copy, y: Vec<impl Copy>) -> impl Copy + Clone { let _ = y; x }
fn main() {
    let c = |_: impl Copy| {};
    let _ = 1u8 as impl Copy;
    let _ = Vec::<impl Copy>::new();
    let _: Option<impl Copy> = None::<u8>;
    c(1);
    // fine: argument and return position, nested in generic arguments,
    // and `Fn() -> impl Trait` in a return type
    let _ = ok(1u8, vec![2u8]);
    let _ = ret();
}
fn ret() -> impl Fn() -> impl Copy {
    || 1u8
}
