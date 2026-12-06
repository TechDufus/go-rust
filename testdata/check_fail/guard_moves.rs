// E0382: a match guard runs whenever its pattern matches, true or not, so
// the locals it moves are moved for the later arms (also through a binding
// of the moved scrutinee) and for an or-pattern's later alternatives.
#![allow(unused_variables, unreachable_patterns, dead_code)]
fn take<T>(_: T) -> bool { false }
fn a(x: String, n: (u8, u8)) { match n { (_, 2) if take(x) => (), (1, _) if take(x) => (), _ => () } }
fn b(s: String) { match 1 { 1 if { drop(s); false } => (), _ => drop(s) } }
fn c(s: String) -> String { match Some(1) { Some(_) if take(s) => String::new(), _ => s } }
fn d(x: String, v: (u8, u8)) { match v { (1, _) | (_, 2) if take(x) => (), _ => () } }
fn e(x: String, v: Option<u8>) { match v { None | Some(_) if take(x) => (), _ => () } }
fn f(a: Option<String>) { match a { Some(_) if take(a) => (), x => () } }
fn g(a: Option<String>) { match a { Some(_) if take(a) => (), Some(ref y) => (), None => () } }
// fine
fn h(x: String) { match 1 { 1 if take(&x) => (), _ => drop(x) } }
fn i(a: Option<String>) { match a { Some(_) if take(a) => (), _ => () } }
fn j(a: Option<String>) { match a { Some(_) if take(a) => (), None => (), Some(_) => () } }
fn k(x: String, v: (u8, u8)) { match v { (1, _) | (_, 2) if take(&x) => (), _ => drop(x) } }
fn l(x: String) { match 1 { 1 if take(&x) => drop(x), _ => () } }
fn m(v: String) { let mut v = v; for _ in 0..3 { drop(v); v = String::new(); } }
fn n(v: String) { loop { if take(1) { drop(v); return; } } }
fn main() {}
