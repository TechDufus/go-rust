// Casting a raw pointer, fn item or fn pointer to an integer is rejected in
// a constant context: const and static initializers, const fns and array
// repeat lengths (inline const blocks too; rustc reports those only when
// the item constants have no such error).
#![allow(unused)]
fn f() {}
const A: usize = &0 as *const i32 as usize;
const fn c(p: *const u8) -> usize { p as usize }
const D: usize = f as usize;
const E: usize = (f as fn()) as usize;
fn main() {
    let _ = [0; (&0 as *const i32) as usize];
    // fine outside constant contexts, and integer-to-pointer casts
    let x = &0 as *const i32 as usize;
}
const fn ok(x: u8) -> usize { x as usize }
const G: *const u8 = 5 as *const u8;
