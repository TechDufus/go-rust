// E0308: a tuple pattern against a type that is not a tuple (String, Vec,
// Option, a user struct), and sub-patterns of struct patterns and of
// array or slice patterns checked against the field or element type.
#![allow(unused)]
struct Foo { x: String }
struct S { f: u8 }
enum E { V { n: bool } }
fn d(foo: Foo) { let (_, t2) = foo.x; }
fn d2(s: S) { let (a, b) = s; }
fn g(s: S) { match s { S { f: Ok(_) } => {} _ => {} } }
fn g2(e: E) { match e { E::V { n: 1 } => {} _ => {} } }
fn i(v: [S; 1]) { match v { [()] => {} } }
// fine
fn j(s: &(u8, u8), v: [u8; 3], foo: &Foo, w: &[S]) {
    let (a, b) = s;
    let [x, rest @ ..] = v;
    match w { [S { f: 1 }, ..] => {} _ => {} }
    let Foo { x } = foo;
}
// fine: the arm binding shadows the scrutinee, and the new `let` is used
fn k(base: Option<String>) -> Option<usize> {
    let base = match base { Some(base) => Some(base.len()), None => None };
    base.as_ref().map(|x| *x)
}
fn main() {}
