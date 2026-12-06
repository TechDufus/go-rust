// E0382: a move made before a `continue` reaches the next iteration, and
// leaves the loop maybe moved. rustc reports each move once: at a later use
// after the loop, else at an earlier use in the loop (the next iteration's),
// else at the move itself.
#![allow(dead_code, unused_variables, unused_mut)]
fn take<T>(_: T) {}
fn a(v: String) { for b in 0..2 { if v.len() == b { take(v); continue; } } }
fn b(v: String) { for b in 0..2 { if v.len() == b { take(v); continue; } } take(v); }
fn c(v: String) { for b in 0..2 { take(v); continue; } take(v); }
fn d(v: String) { for b in 0..2 { if b == 0 { take(v); continue; } } }
fn e(v: String) { for b in 0..2 { if b == 0 { take(v); continue; } } let n = v.len(); }
fn f(v: String) { let mut q = vec![]; for _ in 0..2 { for _ in 0..2 { q.push(v); continue; } } }
fn g(v: String) { let mut n = 0; while n < v.len() { take(v); n += 1; continue; } }
fn h(v: String) { loop { if v.is_empty() { take(v); continue; } break; } }
// fine: the move ends the loop, the local is reassigned before `continue`,
// a clone is moved, or the moved binding is the loop's own (fresh each time)
fn i(v: String) { for _ in 0..2 { take(v); break; } }
fn j(mut v: String) { for _ in 0..2 { take(v); v = String::new(); continue; } }
fn k(v: String) { for _ in 0..2 { take(v.clone()); continue; } take(v); }
fn l(v: Vec<String>) { for s in v { take(s); continue; } }
fn main() {}
