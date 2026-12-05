//~ E0038 E0191
trait HasAssoc {
    type Out;
    fn get(&self) -> Self::Out;
}
trait TwoAssoc {
    type A;
    type B;
}
trait Generic {
    fn g<T>(&self, t: T);
}
trait RetSelf {
    fn me(&self) -> Self;
}
trait SizedSuper: Sized {}
trait AssocConst {
    const C: u8;
}
trait StaticFn {
    fn make() -> u8;
}
trait Fine {
    fn a(&self);
    fn b(self) where Self: Sized;
    fn c<T>(&self, t: T) where Self: Sized;
    fn d() where Self: Sized;
    fn e(&self) -> Self where Self: Sized;
}
trait TakesSelf {
    fn eq(&self, other: Self) -> bool;
}
trait GenericAssoc {
    type G<T>;
}
fn f1(_: &dyn HasAssoc) {}
fn f2(_: &dyn HasAssoc<Out = u8>) {}
fn f3(_: Box<dyn TwoAssoc<A = u8>>) {}
fn f4(_: &dyn Generic) {}
fn f5(_: &dyn RetSelf) {}
fn f6(_: &dyn SizedSuper) {}
fn f7(_: &dyn AssocConst) {}
fn f8(_: &dyn StaticFn) {}
fn f9(_: &dyn Fine) {}
fn f10(_: &dyn TakesSelf) {}
fn f11(_: &dyn GenericAssoc) {}
trait SizedVia: Sized {}
// fine: items bounded by a trait implying Sized need not be dispatchable or specified
trait Exempt {
    type Bar
    where
        Self: SizedVia;
    fn make() -> Self
    where
        Self: SizedVia;
}
fn f12(_: &dyn Exempt) {}
fn main() {}
