//~ E0271
trait Tr {
    type Out;
}
impl Tr for i32 {
    type Out = i32;
}
impl Tr for u8 {
    type Out = u32;
}
fn want<T: Tr<Out = u32>>(_: T) {}
fn want2<T>(_: T)
where
    T: Tr<Out = u32>,
{
}
struct S;
impl Iterator for S {
    type Item = u8;
    fn next(&mut self) -> Option<u8> {
        None
    }
}
fn items<I: Iterator<Item = u32>>(_: I) {}
fn main() {
    want(1i32);
    // fine: the selected impl agrees with the binding
    want(1u8);
    want2(5i32);
    items(S);
}
