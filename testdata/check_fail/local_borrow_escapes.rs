// E0597: a block whose value is used (a `let` initializer, a call argument,
// an assignment) ending in a borrow of one of its own locals (`&v`, `&v.0`,
// `&v[0]`, `v.as_str()`); and `&x` of a local given to a parameter that only
// accepts 'static values (`&'static T`, `&'a T` with `'a: 'static`,
// `T: 'static`).
#![allow(dead_code, unused_variables, unused_must_use, path_statements)]
fn gimme(x: &(u32,)) -> &u32 { &x.0 }
fn st(_: &'static i32) {}
fn bounded<'a: 'static>(_: &'a i32) {}
fn bnd<T: 'static>(_: T) {}
fn a() { let x = gimme({ let v = (22,); &v }); println!("{:?}", x); }
fn b() { let r = { let v = 1; &v }; println!("{}", r); }
fn c() { let x = 0; st(&x); }
fn d() { let x = 0; bounded(&x); }
fn e() { let x = 0; bnd(&x); }
fn f() { drop({ let v = 1; &v }); }
fn g() { let r = { let v = vec![1]; &v[0] }; }
fn h() { let r: &i32 = { let v = 1; &(v) }; }
fn i() { let r = { let v = (1, 2); &v.0 }; }
fn j() { let r = { let v = String::new(); v.as_str() }; }
fn k(n: i32) { st(&n); }
// fine
static S: i32 = 5;
fn l() { st(&S); st(&5); bounded(&7); bnd(&3); }
fn m() { { let v = 1; &v }; let w = 2; let r = { let v = &w; v }; }
fn n() { let r = { let v = 1; &v.clone() }; let s = { let v = 1; v + 1 }; }
fn o() -> usize { let r = { let v = 1; let w = &v; *w }; r }
fn p(n: &'static i32) { st(n); bnd(n); }
fn main() {}
