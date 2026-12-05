trait Ext: Sized + Iterator {
    fn foo(self) -> usize { self.count() }
    fn arr<const N: usize>(self) -> [u8; N] { [1; N] }
}
impl<T: Iterator> Ext for T {}
fn main() {
    println!("{}", (0u32..3).foo());
    println!("{}", vec![1, 2].into_iter().foo());
    println!("{:?}", (0u32..3).arr::<4>());
}
