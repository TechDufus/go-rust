// Region errors ("lifetime may not live long enough", no code): a value of
// a user type returned where its type argument's lifetime is changed
// against the type parameter's variance (covariant `S<T>(T)`, invariant
// `I<T>(*mut T)`, contravariant `C<T>(fn(T))`), and reborrows `&mut **p`
// / `&mut *p.f` that live no longer than the `&mut` dereferenced to reach
// them.
#![allow(dead_code)]
struct S<T>(T);
struct I<T>(*mut T);
struct C<T>(fn(T));
struct W<'a> { pointer: &'a mut isize }
fn co<'min, 'max: 'min>(v: S<&'min ()>) -> S<&'max ()> { v }
fn inv1<'min, 'max: 'min>(v: I<&'max ()>) -> I<&'min ()> { v }
fn inv2<'min, 'max: 'min>(v: I<&'min ()>) -> I<&'max ()> { v }
fn contra<'min, 'max: 'min>(v: C<&'max ()>) -> C<&'min ()> { v }
fn rb<'a, 'b>(p: &'a mut &'b mut isize) -> &'b mut isize { &mut **p }
fn rbf<'a, 'b>(p: &'a mut W<'b>) -> W<'b> { W { pointer: &mut *p.pointer } }
// fine
fn co_ok<'min, 'max: 'min>(v: S<&'max ()>) -> S<&'min ()> { v }
fn contra_ok<'min, 'max: 'min>(v: C<&'min ()>) -> C<&'max ()> { v }
fn inv_ok<'a>(v: I<&'a ()>) -> I<&'a ()> { v }
fn rb_ok<'a, 'b: 'a>(p: &'a mut &'b mut isize) -> &'a mut isize { &mut **p }
fn rb_shared<'a, 'b>(p: &'a mut &'b isize) -> &'b isize { &**p }
fn copy_ptr<'a, 'b>(p: &'a mut &'b mut isize) -> &'b mut isize { loop {} }
fn main() {
    let mut x = 1;
    let mut y = &mut x;
    let z = copy_ptr(&mut y);
    *y += 1;
    *z += 1;
}
