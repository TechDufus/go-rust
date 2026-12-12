// A by-value `self` method of a trait implemented for `&T`, called on a T
// receiver, autorefs the receiver (`impl Foo for &S`, `s.foo()`), also
// through a blanket impl bounded by that trait.
trait Get {
    fn get(self) -> isize;
}
impl<'a> Get for &'a isize {
    fn get(self) -> isize {
        *self + 1
    }
}
trait Foo: Sized {
    fn foo(self) -> u8 {
        7
    }
}
struct S(u8);
impl<'l> Foo for &'l S {}
trait Bar: Sized {
    fn bar(self) -> u8 {
        9
    }
}
impl<T: Foo> Bar for T {}

fn main() {
    let x: isize = 6;
    println!("{}", x.get());
    let s = S(1);
    println!("{} {} {} {}", s.foo(), (&s).bar(), s.bar(), s.0);
}
