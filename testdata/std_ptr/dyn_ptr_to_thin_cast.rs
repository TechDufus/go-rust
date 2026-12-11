// A trait object pointer cast to a thin pointer or usize is its data
// address (crossbeam-channel `Operation::hook`: `r as *mut T as usize`).
trait H {
    fn id(&self) -> u8;
}
struct A(u8);
impl H for A {
    fn id(&self) -> u8 {
        self.0
    }
}

fn addr<T: ?Sized>(r: &mut T) -> usize {
    r as *mut T as *mut u8 as usize
}

fn main() {
    let mut a = A(1);
    let x = addr(&mut a as &mut dyn H);
    let y = &mut a as *mut A as usize;
    println!("{}", x == y);
    let d: &dyn H = &a;
    let p = d as *const dyn H as *const u8;
    println!("{} {}", p as usize == y, d.id());
}
