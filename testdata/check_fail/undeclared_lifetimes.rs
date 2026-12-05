//~ E0261
fn foo(x: &'a str) {}
struct S { x: &'b str }
fn bar<'other: 'a>() -> impl Sized + 'a {}
fn baz<T>() where T: for<'c> Tr<'c> + 'd {}
trait Tr<'x> { fn m(&'y self); type It<'q>: 'z; }
fn ptr(_: for<'c> fn(&'c u8, &'e u8)) {}
struct G<'g>(&'g u8);
impl<'g> G<'g> { fn get(&self) -> &'g u8 { self.0 } fn h(&'g self) {} }
fn ok<'a>(x: &'a u8, y: &'static str, z: &'_ u8) -> &'a u8 { let _w: &'a u8 = x; let _ = (y, z); x }
fn main() {
    let _ = 0.clone::<'m>();
}
