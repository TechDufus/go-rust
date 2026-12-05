//~ E0599
// Associated paths naming nothing: on primitives, type parameters (an
// associated type used as a value), and in patterns.
struct Foo;
enum S { A }
trait Tr { type Item; }
fn g<T: Tr>() { let _ = T::Item; }
fn main() {
    let _ = <i32>::ID;
    let _ = u32::DOESNOTEXIST;
    let foo = 1u32;
    match foo { u32::XXX => {} _ => {} }
    if let Foo::NotEvenReal() = Foo {}
    match S::A { S::B {} => {}, _ => {} }
    // fine
    let _ = u32::MAX;
    let _ = i32::from_str_radix("1", 10);
    let _ = <u8>::BITS;
    let _ = f64::EPSILON;
    match S::A { S::A => {} }
    let _ = i32::ONE;
}
trait One { const ONE: Self; }
impl One for i32 { const ONE: i32 = 1; }
