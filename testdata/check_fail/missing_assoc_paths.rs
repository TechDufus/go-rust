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

// fine: variants, impl and trait constants, Self, aliases, bounded params
trait HasId { const ID: u32; fn new() -> Self; }
#[derive(PartialEq, Eq)]
enum E { A, B(u8), C { x: u8 } }
type Alias = E;
struct K(u32);
impl K { const Z: u32 = 0; }
impl E {
    const DEF: E = E::A;
    fn f(&self) -> u8 {
        match self {
            Self::A => 0,
            Self::B(n) => *n,
            Self::C { x } => *x,
        }
    }
}
impl K {
    fn g(&self) -> bool { match self.0 { Self::Z => true, _ => false } }
}
fn h<T: HasId>() -> (u32, T) { (T::ID, T::new()) }
fn conv<T: TryFrom<u8>>(x: u8) -> Option<T> { T::try_from(x).ok() }
fn fine() {
    let e = E::B(1);
    match e { Alias::A => {} Alias::B(_) => {} Alias::C { .. } => {} }
    let _ = E::A.f();
    let _ = K(1).g();
    match E::A { E::DEF => {} _ => {} }
    let _ = conv::<u16>(3);
    let _ = <u8>::MAX;
    let _ = u8::try_from(3u32);
    let _ = i64::from(3u8);
}
