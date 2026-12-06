// E0308: a block-like expression whose expected type is `()` (a statement
// without `;` before the end of its block, or the tail of a unit function)
// that produces a value: the tail of a block (also `unsafe`/`const`), each
// branch of an `if`/`else` chain, or a `match` whose arms agree on a type
// (reported at the `match`).
#![allow(unused)]
fn a() { { 2 } - 1; }
fn b() { { 2 } }
fn c() { const { 2 } - const { 1 }; }
fn d(x: u8) { match x { 0 => 3, _ => 4 } let y = 1; }
fn e(x: bool) { if x { 1 } else { 2 } let y = 1; }
fn f() { unsafe { 2 } let y = 1; }
fn g(x: bool) { if x { 1 } else if x { 2 } else { 3 } let y = 1; }
fn h(x: bool) { if x { 1 } else { () } let y = 1; }
fn i() { { { 2 } } let y = 1; }
fn j() { { let z = 1; z } let y = 1; }
fn k() -> u8 { { 2 } 3 }
fn l(x: bool) { if x { 1 } else { 2 } }
// fine: the value is discarded by `;`, used, or `()`
fn m() { { 2 }; let y = 1; }
fn n() -> u8 { if true { 1 } else { 2 } }
fn o() { let _ = { 2 }; }
fn p(x: bool) { if x { () } else {} let y = 1; }
fn q(x: u8) { match x { 0 => {} _ => () } let y = 1; }
fn r() { unsafe { let z = 1; } }
fn main() {}
