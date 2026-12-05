//~ E0658
//@ edition: 2018
// Unstable syntax rustc gates before expansion: pinned references, named Fn
// sugar parameters, guard patterns, unsafe binders, move(expr), try bikeshed.
struct Foo;
impl Foo {
    fn sugar(&pin mut self) {}
    fn sugar_const(&pin const self) {}
}
fn takes(_: &pin mut Foo) {}
fn named(_: impl Fn(msg: String)) {}
fn pats(&pin mut _x: &pin mut i32, ref pin const _w: i32) {}
fn guard(_: i32) -> bool { true }
fn main() {
    let _ = || move(2);
    let _x: unsafe<> ();
    if let (x if guard(x)) = 0 {}
    let _ = try bikeshed Option<u8> { 1u8 };
    let _y = &pin mut Foo;
    // fine: a local named pin, plain Fn sugar, move closures, parens
    let pin = 3;
    let _r = &pin;
    let _f = move || pin;
    let _g: &dyn Fn(String) = &|_s| {};
    if let (x) = 0 { let _ = x; }
}
