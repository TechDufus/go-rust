//~ E0053
// Impl methods whose receiver, safety, parameter or return types differ
// from the trait's declaration.
trait T {
    fn len(&self) -> usize;
    fn put(&mut self, x: u8);
    fn unit(&self);
    unsafe fn raw(&self) -> u32;
    fn safe(&self);
    fn obj(&self, other: &mut dyn T);
}
struct S(u8);
impl T for S {
    fn len(&self) -> u32 { 0 }
    fn put(&self, x: u8) { let _ = x; }
    fn unit(&self) -> u8 { 0 }
    fn raw(&self) -> u32 { 0 }
    unsafe fn safe(&self) {}
    fn obj(&self, other: &dyn T) { let _ = other; }
}
// fine: the trait's generics and associated types, Self, async methods
trait Add<Rhs, Out> {
    type Extra;
    fn add(&self, rhs: &Rhs) -> Out;
    fn extra(&self) -> Self::Extra;
    fn me(&self) -> Self;
    async fn later(&self) -> u8;
}
impl Add<S, S> for S {
    type Extra = u8;
    fn add(&self, rhs: &S) -> S { S(self.0 + rhs.0) }
    fn extra(&self) -> u8 { 0 }
    fn me(&self) -> S { S(self.0) }
    async fn later(&self) -> u8 { 0 }
}
fn main() {}
