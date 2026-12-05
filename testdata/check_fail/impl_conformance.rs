//~ E0050 E0185 E0186 E0049 E0053 E0407 E0437 E0438 E0207 E0046 E0323
trait T {
    type A;
    const C: u8;
    fn f(&self, x: u8) -> u8;
    fn g();
    fn h(&self);
    fn k<X>(&self);
    fn l<'a>(&self, x: &'a u8);
    fn m(&self, x: u8);
}
struct S;
impl T for S {
    type A = u8;
    const C: u8 = 1;
    fn f(&self, x: u8, y: u8) -> u8 { x + y }
    fn g(&self) {}
    fn h() {}
    fn k(&self) {}
    fn l(&self, x: &u8) {}
    fn m(&self, x: u16) {}
    fn extra(&self) {}
    type B = u8;
    const D: u8 = 2;
}
struct W<U>(u8, std::marker::PhantomData<U>);
impl<U, V> W<U> {
    fn w(&self) {}
}
trait Q {
    fn q(&self);
}
impl Q for S {
    const q: u8 = 1;
}
// fine: a type and a method may share a name; aliases and `impl Trait`
// arguments, and parameters constrained through a where-clause binding
trait Same {
    type bar;
    fn bar(&self);
    fn take(&self, x: impl Clone);
    fn byte(&self, x: u8);
}
type Byte = u8;
impl Same for S {
    type bar = u8;
    fn bar(&self) {}
    fn take(&self, _x: impl Clone) {}
    fn byte(&self, _x: Byte) {}
}
struct I<T>(T);
impl<T, U> I<T> where T: Iterator<Item = U> {
    fn first(&mut self) -> Option<U> { self.0.next() }
}
fn main() {}
