// E0597: a pattern written with a 'static lifetime argument (`Foo::<'static>(z)`,
// `E::<'static>::V(z)`, in a `let` or a match arm) matched against a local
// holding a borrow of another local forces that borrow to be 'static.
#![allow(dead_code, unused_variables)]
struct Foo<'a>(&'a u32);
struct Bar<'a> { field: &'a u32 }
enum E<'a> { V(&'a u32), W { field: &'a u32 } }
fn a() { let y = 22; let foo = Foo(&y); let Foo::<'static>(_z) = foo; }
fn b() { let y = 22; let foo = Foo(&y); match foo { Foo::<'static>(_z) => {} } }
fn c() { let y = 22; let foo = Bar { field: &y }; let Bar::<'static> { field } = foo; }
fn d() { let y = 22; let foo = E::V(&y); match foo { E::<'static>::V(_z) => {} _ => {} } }
// fine
static Y: u32 = 3;
fn e() { let foo = Foo(&Y); let Foo::<'static>(_z) = foo; }
fn f<'a>(y: &'a u32) { let foo = Foo(y); let Foo::<'a>(_z) = foo; }
fn g() { let y = 22; let foo = Foo(&y); let Foo(_z) = foo; let Foo::<'_>(_w) = Foo(&y); }
fn main() {}
