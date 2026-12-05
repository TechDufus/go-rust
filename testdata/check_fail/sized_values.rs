//~ E0277
struct Fat<T: ?Sized> { ptr: T }
struct Plain<T>(T);
trait Foo<T> {}
impl Foo<[isize]> for usize {}
trait Bar: Sized {}
impl Bar for [usize] {}
extern "C" {
    static symbol: [usize];
}
trait Tr {
    fn f() -> Plain<Self>;
}
struct Holder<T: ?Sized> {
    _t: Plain<T>,
}
fn main() {
    let array: &[isize] = &[1];
    let _x: Box<[isize]> = Box::new(*array);
    let _y: Box<str> = Box::new(*"hello");
    let g: &Fat<[isize]> = &Fat { ptr: [1] };
    let _h: &Fat<Fat<[isize]>> = &Fat { ptr: *g };
    // fine: sized derefs, ?Sized parameters, Self in a Sized trait
    let n = &5u8;
    let _z = Box::new(*n);
    let _w: &Fat<[isize]> = &Fat { ptr: [1, 2] };
}
trait Ok2: Sized { fn g() -> Plain<Self>; }
struct Fine<T: ?Sized> { _p: Box<T> }
fn ctor(g: &Fat<[isize]>) {
    let _ = TupleFat(*g);
}
struct TupleFat<T: ?Sized>(T);
#[allow(unused)]
fn uses(g: &TupleFat<[isize]>) -> &TupleFat<[isize]> { g }
