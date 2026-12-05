//~ E0308
trait Convert<Target> {
    fn convert(&self) -> Target;
}
impl Convert<u32> for i32 {
    fn convert(&self) -> u32 {
        *self as u32
    }
}
fn test<T, U>(_: T, _: U)
where
    T: Convert<U>,
{
}
fn test2<T: Convert<U>, U>(_: T, _: U) {}
trait Two<A> {}
impl Two<u8> for bool {}
impl Two<u16> for bool {}
fn two<T: Two<U>, U>(_: T, _: U) {}
fn main() {
    test(22i32, 44i32);
    test2(1i32, 2i32);
    test(1i32, 2u32);
    test(1i32, 2);
    two(true, 3u16);
    two(true, 3u8);
}
