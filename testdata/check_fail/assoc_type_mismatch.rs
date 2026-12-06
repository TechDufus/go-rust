// E0271: associated-type equality constraint mismatches (supertrait assoc
// types, untyped integer literals, generic type parameters, opaque `impl Trait`
// returns, generic impls, blanket-impl where clauses, impl associated-type
// bounds, iterator `.chain(...)` item mismatches, async closures and
// self-returning closure bounds), plus valid look-alikes.
#![allow(dead_code, unused_variables)]

trait Foo {
    type X;
    type Y;
}
fn want_x<T: Foo<X = u32>>(_: &T) {}
fn want_y<T: Foo<Y = i32>>(_: &T) {}

fn have_x_want_y<T: Foo<X = u32>>(t: &T) {
    want_y(t);
}
fn have_xy_ok<T: Foo<X = u32, Y = i32>>(t: &T) {
    want_x(t);
    want_y(t);
}

// Supertrait associated type
trait Vehicle {
    type Color;
}
trait Car: Vehicle {}
struct Black;
struct Blue;
struct ModelT;
struct ModelU;
impl Vehicle for ModelT {
    type Color = Black;
}
impl Car for ModelT {}
impl Vehicle for ModelU {
    type Color = Blue;
}
impl Car for ModelU {}

fn black_car<C: Car<Color = Black>>(_: C) {}

// Untyped integer literal
trait IntTrait {
    type A;
}
struct Marker;
impl IntTrait for isize {
    type A = usize;
}
fn need_marker<I: IntTrait<A = Marker>>(_: I) {}
fn need_usize<I: IntTrait<A = usize>>(_: I) {}

// Impl associated-type bound referencing `Self::Ok`
trait Bar {
    type Ok;
    type Sibling: Bar2<Ok = Self::Ok>;
}
trait Bar2 {
    type Ok;
}
struct S1;
struct S2;
struct S3;
impl Bar for S1 {
    type Ok = ();
    type Sibling = S2;
}
impl Bar for S3 {
    type Ok = u32;
    type Sibling = S2;
}
impl Bar2 for S2 {
    type Ok = u32;
}

// Return-position `impl Trait` assoc constraints
trait Base {
    type Item;
}
trait Sub: Base {}
struct HasU32;
impl Base for HasU32 {
    type Item = u32;
}
impl Sub for HasU32 {}

fn make_sub() -> impl Sub {
    HasU32
}
fn bad_rpit_opaque() -> impl Sub<Item = i32> {
    make_sub()
}
fn ok_rpit_opaque() -> impl Sub {
    make_sub()
}

// Blanket impl where-clause assoc constraint
trait Super {
    type Assoc;
}
impl Super for () {
    type Assoc = u8;
}
trait Blanket {}
impl<T> Blanket for T where T: Super<Assoc = ()> {}

fn bad_rpit_blanket() -> impl Blanket {
    ()
}

// Generic impl vs unconstrained projection `T::Out`
struct Wrap<T>(T);
trait WrapLike {
    type Output;
}
impl<T> WrapLike for Wrap<T> {
    type Output = T;
}
trait Proj {
    type Out;
}
fn bad_rpit_proj<T: Proj>() -> impl WrapLike<Output = T::Out> {
    Wrap(())
}

// Closure & async-closure return type mismatches
fn closure_ret_self<T: FnOnce() -> T>(f: T) -> T {
    f()
}
fn wants_box_fn<X>(_f: impl FnOnce() -> Box<X>) {}

fn main() {
    black_car(ModelT);
    black_car(ModelU);

    let a = 42;
    need_marker(a);
    let b = 42;
    need_usize(b);

    let _c1 = [0, 1, 2].iter().chain([3, 4, 5].into_iter());
    let _c2 = [0, 1, 2].into_iter().chain([3, 4, 5].iter());
    let _ok1 = [0, 1, 2].iter().chain([3, 4, 5].iter());
    let _ok2 = [0, 1, 2].into_iter().chain([3, 4, 5].into_iter());

    closure_ret_self(|| 4);
    wants_box_fn(async move || {});
}
