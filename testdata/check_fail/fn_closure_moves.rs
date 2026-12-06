// E0507: a closure written where an `Fn`/`FnMut` closure is required (a
// bounded argument, `impl Fn` return, `Box<dyn Fn>` return or annotated let)
// takes that kind, so moving a captured local in its body, also as its value
// (`move || x`), is an error at the move. Bound to a local first, it is E0525.
#![allow(dead_code, unused_variables)]
fn call<F: Fn()>(f: F) { f() }
fn call_mut<F: FnMut()>(mut f: F) { f() }
fn call_once<F: FnOnce()>(f: F) { f() }
fn a() { let x = String::new(); call(|| drop(x)); }
fn b() { let x = String::new(); call_mut(move || { let y: String = x; }); }
fn c() -> Box<dyn Fn() -> String> { let x = String::new(); Box::new(move || x) }
fn d() { let x = String::new(); let f = || drop(x); call(f); }
fn e(x: String) -> impl Fn() { move || drop(x) }
fn la() { let x = String::new(); let f: Box<dyn Fn()> = Box::new(move || drop(x)); }
fn lb() -> impl FnMut() -> String { let x = String::new(); move || x }
fn lc() -> Box<dyn FnMut()> { let x = String::new(); Box::new(move || { let y = x; }) }
// fine
fn g() { let x = String::new(); call_once(|| drop(x)); }
fn h() { let x = String::new(); call(move || println!("{}", x)); }
fn i() { let x = 1u8; call(move || drop(x)); }
fn j() { let x = String::new(); call(|| { let y = &x; }); }
fn ld() -> impl FnOnce() -> String { let x = String::new(); move || x }
fn le() -> Box<dyn FnOnce()> { let x = String::new(); Box::new(move || drop(x)) }
fn lf() -> impl Fn() -> usize { let x = String::new(); move || x.len() }
fn lg() -> Box<dyn Fn() -> String> { let x = String::new(); Box::new(move || x.clone()) }
fn lh() -> impl Fn() -> u8 { let x = 1u8; move || x }
fn main() {}
