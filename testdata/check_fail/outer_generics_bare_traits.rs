//~ E0782 E0401
trait Tr {
    fn f(&self) {}
}
impl Tr for u8 {}
fn a(_: &Tr) {}
fn b(_: Box<Tr + Send>) {}
fn outer<T: Copy>(x: T) {
    fn inner(y: T) -> T {
        y
    }
    struct Inner(T);
    let _ = x;
}
fn consts<const N: usize>() {
    fn c() -> [u8; N] {
        [0; N]
    }
}
fn main() {
    let _: &dyn Tr = &1u8;
    let _: Box<dyn Tr> = Box::new(1u8);
    // fine: a generic parameter named like a trait, `dyn` objects, and
    // inner items with their own generics
    fn shadow<Tr>(x: Tr) -> Tr {
        x
    }
    fn own<T: Copy>(x: T) -> T {
        fn inner<T>(y: T) -> T {
            y
        }
        inner(x)
    }
    let _ = shadow(1u8);
    let _ = own(2u8);
}
