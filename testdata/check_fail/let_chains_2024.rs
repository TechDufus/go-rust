//@ edition: 2024
// Let chains are accepted in edition 2024; `let` elsewhere is still an error.
fn a() { let _ = !let y = 42; }
fn b() { let _ = &&let Some(x) = Some(42); }
fn c() { match 1 { () if (let 0 = 1) => {} _ => {} } }
fn d() { let _ = (let x = 1); }
fn e() { if (let Some(_) = Some(1)) {} }
fn f() { while let Some(_) = None::<u8> && let true = false {} }
fn g() { foo(let x = 1); }
fn foo(_: bool) {}
// fine
fn h() { if let Some(_) = Some(1) && true {} }
fn i() { while let Some(_) = None::<u8> {} }
fn j() { if true && let Some(_) = Some(1) {} }
fn main() {}
