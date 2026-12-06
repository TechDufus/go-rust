use std::fmt::{self, Debug, Display};
use std::future::Future;
use std::ops::Mul;
use std::pin::Pin;
use std::task::{Context, Poll};

// 1. Std trait method conformance (Drop, Future, Display, Iterator, Mul).
struct BadDrop;
impl Drop for BadDrop {
    fn drop(self) {}
}

struct BadFuture;
impl Future for BadFuture {
    type Output = ();
    fn poll(self, _: &mut Context<'_>) -> Poll<()> {
        todo!()
    }
}

struct BadDisplay;
impl Display for BadDisplay {
    fn fmt(&self, _x: &str) -> () {}
}

struct BadIter;
impl Iterator for BadIter {
    type Item = i32;
    fn next(&mut self) -> Result<i32, i32> {
        Ok(0)
    }
}

struct Vec1(f64);
impl Mul<f64> for Vec1 {
    type Output = Vec1;
    fn mul(self, s: &f64) -> Vec1 {
        Vec1(self.0 * *s)
    }
}

struct Vec2(f64);
impl Mul<f64> for Vec2 {
    type Output = i32;
    fn mul(self, _s: f64) -> f64 {
        0.0
    }
}

// 2. Receiver mismatch (`self` vs `Box<Self>`, `&self` vs `self` on generic self)
//    and omitted `()` return type against non-unit trait return.
trait RecvTrait {
    fn foo(self);
    fn bar(self) -> Option<()>;
}
impl RecvTrait for BadFuture {
    fn foo(self: Box<Self>) {}
    fn bar(self) {}
}

trait Insertable {
    type Values;
    fn values(&self) -> Self::Values;
}
impl<T> Insertable for Option<T> {
    type Values = ();
    fn values(self) -> Self::Values {}
}

// 3. Default trait type parameters (`T = ()`, `K = Self`).
trait DefaultParams<T = (), K = Self> {
    fn foo() -> T;
    fn bar() -> K;
}
struct S;
impl DefaultParams for S {
    fn foo() -> u32 {
        0
    }
    fn bar() -> u32 {
        0
    }
}

// 4. Const generic parameter type mismatch.
trait Bits {
    fn bit<const I: u8>(self) -> bool;
}
impl Bits for u8 {
    fn bit<const I: usize>(self) -> bool {
        let _ = I;
        false
    }
}

// 5. Reordered method type parameters and APIT (`impl Trait`) ordering.
trait Reorder {
    fn b<C: Clone, D>(&self, x: C) -> C;
}
impl Reorder for S {
    fn b<F: Clone, G>(&self, x: G) -> G {
        x
    }
}

trait Apit {
    fn foo<A: Debug>(&self, a: &A, b: &impl Debug);
}
impl Apit for () {
    fn foo<B: Debug>(&self, _a: &impl Debug, _b: &B) {}
}

// 6. `async fn` against concrete non-opaque return, and RPIT wrapper mismatch.
trait BoxedFut {
    fn f(&self) -> Pin<Box<dyn Future<Output = i32> + '_>>;
}
impl BoxedFut for i32 {
    async fn f(&self) -> i32 {
        *self
    }
}

struct Wrapper<T>(T);
trait DeepRpit {
    fn bar() -> Wrapper<impl Sized>;
}
impl DeepRpit for () {
    fn bar() -> i32 {
        0
    }
}

// 7. Valid look-alikes that must stay accepted.
struct Good;
impl Display for Good {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("good")
    }
}
impl Future for Good {
    type Output = ();
    fn poll(self: Pin<&mut Self>, _: &mut Context<'_>) -> Poll<()> {
        Poll::Ready(())
    }
}
impl Iterator for Good {
    type Item = i32;
    fn next(&mut self) -> Option<i32> {
        None
    }
}
impl DefaultParams for Good {
    fn foo() {}
    fn bar() -> Good {
        Good
    }
}
impl DeepRpit for Good {
    fn bar() -> Wrapper<i32> {
        Wrapper(0)
    }
}
trait ImplFut {
    fn f(&self) -> impl Future<Output = i32>;
}
impl ImplFut for i32 {
    async fn f(&self) -> i32 {
        *self
    }
}
trait ExplicitRef {
    fn f(&self);
}
impl ExplicitRef for Good {
    fn f(self: &Good) {}
}

fn main() {}
