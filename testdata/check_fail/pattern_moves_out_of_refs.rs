// E0507: patterns that bind a non-Copy part by value out of a place behind
// a reference (`match *s { S(v) => .. }`, `let X(t) = *s;`), and `mut`
// bindings under default binding modes (`let (a, mut b) = p;` with `p: &_`),
// which bind by value; rustc points at the matched expression.
#![allow(dead_code, unused_variables, unused_mut)]
struct S(String);
struct X(String);
enum Foo { Foo1(String, String), Foo2 }
fn a(s: &S) -> String { match *s { S(v) => v } }
fn b(s: &X) { let X(_t) = *s; }
fn c(f: &Foo) { match *f { Foo::Foo1(n, _) => {} Foo::Foo2 => {} } }
fn d(p: &(String, String)) { let (a, mut b) = p; }
fn e(x: &Option<String>) { if let Some(s) = *x {} }
fn h(tups: &Vec<(u8, String)>) { for (n, mut m) in tups {} }
// fine: `ref`, wildcards, Copy parts, matching the reference itself, and
// `mut` bindings of Copy parts (by value, also under default binding modes)
fn i(s: &S) -> usize { match *s { S(ref v) => v.len() } }
fn j(s: &S) { let S(_) = *s; }
fn k(x: &Option<u8>) { match *x { Some(n) => {} None => {} } }
fn l(p: &(String, String)) { let (a, b) = p; }
fn n(s: &S) -> usize { match s { S(v) => v.len() } }
fn o(x: &Option<String>) { if let Some(ref s) = *x {} }
fn q(p: &(u8, String)) -> u8 { let (mut a, _) = p; a += 1; a }
fn r(v: &Vec<(i32, i32)>) { for (mut x, y) in v { x *= *y; } }
fn main() {}
