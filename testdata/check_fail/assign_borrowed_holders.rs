//~ E0506
// Assignments to places a live borrow holds: through a Drop holder (live
// until its scope ends), `ref` bindings of a match, a constructor's loan.
struct Wrap<'p> { p: &'p mut i32 }
impl<'p> Drop for Wrap<'p> { fn drop(&mut self) { *self.p += 1; } }
struct Plain<'p> { p: &'p mut i32 }
fn drop_holder() {
    let mut x = 0;
    let _wrap = Wrap { p: &mut x };
    x = 1;
}
fn arms() {
    let mut x: Option<isize> = None;
    match x {
        None => { x = Some(0); }
        Some(ref i) => { x = Some(*i + 1); drop(i); }
    }
    let _ = x;
}
fn ctor() {
    let mut y = 2;
    let o = Some(&y);
    y = 3;
    let _ = o;
}
// fine: holders without Drop or not used again, moved Drop holders
fn ok() {
    let mut x = 0;
    let _plain = Plain { p: &mut x };
    x = 1;
    let mut z = 0;
    let w = Wrap { p: &mut z };
    drop(w);
    z = 2;
    let mut m: Option<isize> = None;
    match m { Some(ref i) => { let _ = *i; m = None; } None => {} }
    let mut q = 5;
    let o = Some(&q);
    let _ = o;
    q = 6;
    let _ = (x, z, m, q);
}
// fine: a Drop holder moved before the assignment (also in a loop) and
// reassigned; field-level ref bindings with a later destructuring
fn moved_in_loop() {
    let mut base = 0;
    let mut wrapper = Wrap { p: &mut base };
    loop {
        drop(wrapper);
        base = 1;
        wrapper = Wrap { p: &mut base };
    }
}
struct U;
fn fields() {
    let mut tup = (U, U, U, U, U);
    let (ref mut _x0, _, _, ref _x3, _x4) = tup;
    let (_, _, _, _y3, _) = tup;
    *_x0 = U;
}
fn main() { fields(); if false { moved_in_loop(); } drop_holder(); arms(); ctor(); ok(); }
