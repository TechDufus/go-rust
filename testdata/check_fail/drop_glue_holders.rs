// E0506: a struct without its own Drop impl whose field implements Drop
// (drop glue) uses what it holds when its scope ends, so assigning to a local
// it borrows is an error while it is alive, also after a field without Drop
// was moved out of it.
#![allow(warnings)]
struct Wrap<'p> { p: &'p mut i32 }
impl<'p> Drop for Wrap<'p> { fn drop(&mut self) { *self.p += 1; } }
struct Foo<'p> { a: String, b: Wrap<'p> }
struct Deep<'p> { f: Foo<'p> }
struct Plain<'p> { a: String, p: &'p mut i32 }
fn a() { let mut x = 0; let foo = Foo { a: String::new(), b: Wrap { p: &mut x } }; x = 1; }
fn b() { let mut x = 0; let foo = Foo { a: String::new(), b: Wrap { p: &mut x } }; drop(foo.a); x = 1; }
fn c() { let mut x = 0; let d = Deep { f: Foo { a: String::new(), b: Wrap { p: &mut x } } }; x = 1; }
// still an error after the Drop field was moved out and dropped: the rest of
// foo is dropped at the end of its scope, which keeps its lifetime alive
fn c2() { let mut x = 0; let foo = Foo { a: String::new(), b: Wrap { p: &mut x } }; drop(foo.b); x = 1; }
fn c3() { let mut x = 0; let foo = Foo { a: String::new(), b: Wrap { p: &mut x } }; let w = foo.b; drop(w); x = 1; }
// fine: no Drop anywhere, the holder moved away, or dropped first
fn d() { let mut x = 0; let p = Plain { a: String::new(), p: &mut x }; x = 1; }
fn e() { let mut x = 0; let foo = Foo { a: String::new(), b: Wrap { p: &mut x } }; drop(foo); x = 1; }
fn f() { let mut x = 0; { let foo = Foo { a: String::new(), b: Wrap { p: &mut x } }; } x = 1; }
fn main() {}
