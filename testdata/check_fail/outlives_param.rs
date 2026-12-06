// E0309 / E0310: type parameters (and `Self` in traits, and `impl Trait`
// parameters) that must outlive `'a` or `'static`, plus valid look-alikes.
#![allow(dead_code)]

use std::any::Any;
use std::cell::Cell;
use std::fmt::Debug;

trait Tr {}
impl<T> Tr for T {}

trait StaticTr: 'static {}
trait Is<'a>: 'a {}

struct Wrap<T>(T);
struct NeedStatic<T: 'static>(T);
struct RefOk<'a, T: 'a>(&'a T);
struct Inv<'a>(Option<&'a mut &'a isize>);

// 1. Struct field using a type requiring `'static` (RFC 2093 does not infer `'static`).
struct BadStaticField<U> {
    bar: NeedStatic<U>,
}
struct OkStaticField<U: 'static> {
    bar: NeedStatic<U>,
}
struct OkRfc2093Field<'a, U> {
    bar: RefOk<'a, U>,
}

// 2. Impl associated types containing `&'a T` or `RefOk<'a, T>` without `T: 'a`.
trait HasOut<'a, T> {
    type Out;
}
impl<'a, T> HasOut<'a, T> for usize {
    type Out = &'a T;
}
impl<'a, T> HasOut<'a, T> for u32 {
    type Out = RefOk<'a, T>;
}
impl<'a, T: 'a> HasOut<'a, T> for u8 {
    type Out = &'a T;
}
impl<'a, T> HasOut<'a, T> for &'a T {
    type Out = &'a T;
}

trait Stream {
    type Item<'a> where Self: 'a;
}
struct SliceStream<'b, T>(&'b T);
impl<'b, T: 'b> Stream for SliceStream<'b, T> {
    type Item<'a> = &'a T where Self: 'a;
}

// 3. Trait object coercions (`Box::new(v)`, `as Box<dyn ...>`, `x: Box<T>`,
//    and `Box<dyn Any>` struct fields) and `impl Trait + 'static` / `+ 'a`.
fn box_static<T: Tr>(v: T) -> Box<dyn Tr + 'static> {
    Box::new(v) as Box<dyn Tr + 'static>
}
fn box_region<'a, 'b, T: Tr + 'a>(v: T) -> Box<dyn Tr + 'b> {
    Box::new(v) as Box<dyn Tr + 'b>
}
fn box_wrap<R>(r: R) -> Box<dyn Tr> {
    Box::new(Wrap(r))
}
fn box_coerce<'a, T: Debug>(x: Box<T>) -> Box<dyn Debug + 'a> {
    x
}
fn rpit_static<T>(x: T) -> impl Tr + 'static {
    x
}
fn rpit_region<'a, T>(x: T) -> impl Tr + 'a {
    x
}

// Valid look-alikes for trait objects and RPIT.
fn ok_box_region<'a, 'b: 'a, T: Debug + 'b>(x: Box<T>) -> Box<dyn Debug + 'a> {
    x
}
fn ok_rpit_no_lt<T>(x: T) -> impl Tr {
    x
}
struct FnHolder<'b> {
    pred: Box<dyn FnMut(char) -> bool + 'b>,
}
fn ok_fn_holder<'b, F: FnMut(char) -> bool + 'b>(f: F) -> FnHolder<'b> {
    FnHolder { pred: Box::new(f) }
}

struct AnyHolder {
    value: Box<dyn Any>,
}
impl AnyHolder {
    fn bad_any<'a, T: 'a>(value: T) -> Self {
        Self { value: Box::new(value) }
    }
    fn ok_any<T: 'static>(value: T) -> Self {
        Self { value: Box::new(value) }
    }
}

// 4. Generic calls with `T: 'a` and `impl Trait + 'static`.
fn require_outlives<'a, T: 'a>(_c: Cell<&'a usize>, _t: T) {}
fn require_inv<'a, T: 'a>(_t: T, _lt: Inv<'a>) {}
fn require_static_apit(_d: impl Debug + 'static) {}

fn call_bad<'a, T>(c: Cell<&'a usize>, t: T) {
    require_outlives(c, t);
}
fn call_ok_local<T>(t: T) {
    let x = 22usize;
    let c = Cell::new(&x);
    require_outlives(c, t);
}
fn call_ok_super<'a, A: StaticTr, B: Is<'a>>(a: A, b: B, lt: Inv<'a>) {
    require_inv(a, lt);
    require_inv(b, Inv(None));
}
fn call_bad_apit(d: impl Debug) {
    require_static_apit(d);
}
fn call_ok_apit(d: impl Debug + 'static) {
    require_static_apit(d);
}

trait SelfInTrait<'a>: Sized {
    fn bad_self(self, lt: Inv<'a>) {
        require_inv(self, lt);
    }
}
trait SelfStaticInTrait<'a>: Sized + StaticTr {
    fn ok_self(self, lt: Inv<'a>) {
        require_inv(self, lt);
    }
}

fn main() {}
