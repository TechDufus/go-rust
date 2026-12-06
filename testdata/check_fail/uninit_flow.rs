// E0381: a `let x;` local used where some path to the use leaves it
// unassigned: an `if` without `else` or with an `else` that does not assign,
// a `match` arm that does not, the right side of `&&`/`||`, a `for` body,
// and a `loop` or labeled block exited by a `break` before the assignment.
// Reported once per local.
#![allow(unused_assignments, unused_variables, unreachable_code, unused_labels, unused_must_use)]
fn foo(_: i32) {}
fn c() -> bool { true }
fn it() -> Option<i32> { None }
fn a() { let x: i32; if c() { x = 1; } foo(x); }
fn b() { let x: i32; if c() { x = 1; } else if c() { x = 2; } else { } foo(x); }
fn d() { let x: i32; match c() { true => x = 1, false => {} } foo(x); }
fn e() { let i: i32; println!("{}", false || { i = 5; true }); println!("{}", i); }
fn f() { let z: i32; if c() || { z = 3; true } { foo(z); } }
fn g() { let z: i32; let _ = (c() && { z = 3; true }) || z == 3; }
fn h() { let x: i32; if c() { } else { x = 1; } foo(x); }
fn i() { let x: i32; loop { match it() { Some(v) => { x = v; break; } None => break } } foo(x); }
fn j() { let x: i32; 'l: { if c() { break 'l; } x = 1; } foo(x); }
// fine: assigned on every path that reaches the use
fn l1() { let x: i32; if c() { x = 1; } else { x = 2; } foo(x); }
fn l2() { let x: i32; if c() { x = 1; } else { return; } foo(x); }
fn l3() { let x: i32; match c() { true => x = 1, false => panic!() } foo(x); }
fn l4() { let x: i32; if { x = 1; c() } { } foo(x); }
fn l5() { let x: i32; match c() { true if { true } => x = 1, _ => x = 2 } foo(x); }
fn l6() { let z: i32; true && { z = 3; true } && z == 3; }
fn l7() { let z: i32; if false || { z = 3; false } || z == 3 {} }
fn l8() { let z: i32; if c() || { z = 3; false } {} else { foo(z); } }
fn l9() { let z: i32; if !c() || { z = 3; false } { return; } foo(z); }
fn l10() { let x: i32; loop { x = 1; break; } foo(x); }
fn l11() { let x: i32; loop { match it() { Some(v) => { x = v; break; } None => return } } foo(x); }
fn l12() { let x: i32; 'l: loop { for _ in 0..3 { break; } x = 1; break 'l; } foo(x); }
fn l13() { let x: i32; 'l: { if c() { x = 1; break 'l; } x = 2; } foo(x); }
fn l14() { let x: i32; let y = loop { if c() { x = 2; break 5; } }; foo(x + y); }
fn main() {}
