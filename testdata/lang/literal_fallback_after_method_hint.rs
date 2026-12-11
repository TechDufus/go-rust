// An unsuffixed literal typed by a trait method implemented only for usize
// (`let x: Box<_> = Box::new(3); x.double()`): the checker's `{integer}`
// fallback (i32) must not override the type the method call fixes.
trait Double {
    fn double(self: Box<Self>) -> usize;
}
impl Double for usize {
    fn double(self: Box<usize>) -> usize {
        *self * 2
    }
}

trait Half {
    fn half(&self) -> u8;
}
impl Half for u8 {
    fn half(&self) -> u8 {
        *self / 2
    }
}

fn main() {
    let x: Box<_> = Box::new(3);
    println!("{}", x.double());
    let y = 200;
    println!("{}", y.half());
    let z = 7;
    println!("{}", z);
}
