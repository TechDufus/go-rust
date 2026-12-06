// E0276: impl has stricter requirements than trait (methods and GATs), plus
// valid look-alikes whose bounds are implied by supertraits, impl headers,
// blanket impls, or well-formedness.
#![allow(dead_code)]

use std::any::Any;

trait A {}
trait B: A {}
trait C: A {}
trait Blanket {}
impl<T: A> Blanket for T {}
trait Getter<T> {}
trait HasAssoc {
    type Assoc;
}

trait Methods {
    fn m1<T>(x: T);
    fn m2<T: Eq>();
    fn m3<T: A>();
    fn m4<T: B>();
    fn m5<G: Getter<isize>>();
    fn m6<T: ?Sized>();
    fn m7<T: ?Sized>();
    fn m8<'a: 'a>(s: &'a str);
    // valid look-alikes
    fn ok_copy<T: Copy>();
    fn ok_ord<T: Ord>();
    fn ok_sub<T: B>();
    fn ok_blanket<T: A>();
    fn ok_fewer<T: A + Eq>();
    fn ok_sized<T>();
    fn ok_any<T: Any>();
    fn ok_fn<F: Fn()>();
}

impl Methods for () {
    fn m1<T>(_x: T) where T: Copy {}
    fn m2<T: Ord>() {}
    fn m3<T: B>() {}
    fn m4<T: C>() {}
    fn m5<G: Getter<usize>>() {}
    fn m6<T>() {}
    fn m7<T: ?Sized>() where T: Sized {}
    fn m8<'a: 'a>(_s: &'a str) where 'a: 'static {}
    // valid look-alikes
    fn ok_copy<T: Clone>() {}
    fn ok_ord<T: Eq + PartialOrd + PartialEq>() {}
    fn ok_sub<T: A>() {}
    fn ok_blanket<T: Blanket>() {}
    fn ok_fewer<T: A>() {}
    fn ok_sized<T: Sized>() {}
    fn ok_any<T: 'static>() {}
    fn ok_fn<F: FnMut() + FnOnce()>() {}
}

trait Regions<'a, 'b, T: ?Sized, U> {
    fn r1();
    fn r2() where T: 'a;
    fn r3<F>() where F: std::fmt::Debug + 'a;
    fn ok_wf<F>(x: &'a F);
}

impl<'a, 'b, U: Iterator> Regions<'a, 'b, U::Item, U> for () {
    fn r1() where 'a: 'b {}
    fn r2() where U: 'a {}
    fn r3<F>() where F: std::fmt::Debug + 'static {}
    fn ok_wf<F>(_x: &'a F) where F: 'a {}
}

trait Gat {
    type Assoc1<T>;
    type Assoc2<'a, 'b> where 'a: 'b;
    type Assoc3<'a>;
    type OkSelf<'a> where Self: 'a;
}

impl<'x, P: HasAssoc> Gat for &'x P {
    type Assoc1<T> = () where T: Iterator;
    type Assoc2<'a, 'b> = () where 'b: 'a;
    type Assoc3<'a> = () where <P as HasAssoc>::Assoc: 'a;
    type OkSelf<'a> = () where 'x: 'a, P: 'a;
}

// Well-formedness elaboration (`fn(T): 'a => T: 'a`, `[U]: 'a => U: 'a`,
// `P: 'a => <P as HasAssoc>::Assoc: 'a`) and impl-header bounds must stay accepted.
trait Elaborate<'a, T: ?Sized> {
    fn f() where T: 'a;
}
impl<'a, T> Elaborate<'a, fn(T)> for () {
    fn f() where T: 'a {}
}
impl<'a, U> Elaborate<'a, [U]> for () {
    fn f() where U: 'a {}
}
impl<'a, P: HasAssoc + 'a> Elaborate<'a, ()> for P {
    fn f() where <P as HasAssoc>::Assoc: 'a {}
}

fn main() {}
