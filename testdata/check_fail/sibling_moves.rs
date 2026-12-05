//~ E0382
// A value moved by an operand evaluated left to right (tuple, array and
// struct-literal elements, call arguments, by-value operators) is moved for
// the operands after it; a `move` closure capturing a moved value is
// reported at the closure.
use std::rc::Rc;
#[derive(Clone)]
struct S(u8);
fn take(_: S) -> u8 { 0 }
fn two(_: S, _: u8) {}
fn dup<T>(x: T) -> (T, T) { (x, x) }
fn dup_rc(t: Rc<u8>) -> (Rc<u8>, Rc<u8>) { (t, t) }
fn sum(g: S) -> u8 { take(g) + take(g) }
fn closure_after_move() {
    let t = Box::new(1);
    let _u = t;
    let _c = move || *t + 1;
}
fn copies<T: Copy>(x: T) -> (T, T) { (x, x) }
fn refs(x: &String) -> (&String, &String) { (x, x) }
fn main() {
    let s = S(1);
    two(s, s.0);
    let u = S(3);
    let _ = [u, u];
    // fine: reads before the move, copies, clones, references
    let w = S(4);
    let _ = S(w.0 + take(w));
    let a = S(5);
    let _ = (a.clone(), a);
    let b = S(6);
    two(b.clone(), b.0);
    let n = 3;
    let _ = (n, n);
    let _ = copies(1u8);
    let st = String::new();
    let _ = refs(&st);
    let d = S(8);
    let _c = move || take(d);
    let _ = (dup(1), dup_rc(Rc::new(1)), sum(S(0)));
    closure_after_move();
}
