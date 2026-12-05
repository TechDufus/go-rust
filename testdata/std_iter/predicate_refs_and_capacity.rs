trait Ext: Sized + Iterator {
    fn n(self) -> usize { self.count() }
}
impl<T: Iterator> Ext for T {}
fn same(x: u8) -> u8 { x }
fn main() {
    let v = vec![1, 2, 3];
    println!("{}", v.iter().map(|x| x + 1).n());
    println!("{}", v.iter().filter(|x| **x > 1).rev().n());
    println!("{}", (0..5).zip(1..3).n());
    let mut a = *b"foo";
    a[0] = b'g';
    println!("{:?} {:?}", a, b"foo");
    let f: fn(u8) -> u8 = same;
    let g: fn(u8) -> u8 = unsafe { std::mem::transmute(f) };
    println!("{} {}", g(4), f == g);
    let h = std::collections::BinaryHeap::<()>::with_capacity(1 << 40);
    println!("{}", h.capacity() >= 1 << 40);
    println!("{}", u128::from(5u8));
}
