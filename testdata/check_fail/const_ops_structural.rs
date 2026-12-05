//~ noncode:5
struct A<const N: usize>([u8; N]);
struct B<const N: usize>([u8; N + 1]);
fn f<const N: usize>() -> [u8; { N }] { [0; N] }
fn g<T>() { let _ = [0u8; std::mem::size_of::<T>()]; }
fn h<const N: usize>() { let _ = [0u8; N * 2]; }
fn ok() { let _ = [0u8; 3 + 1]; }
struct Order<T, 'a>(&'a T);
#[derive(PartialEq)]
struct D(u8);
struct NoEq(u8);
impl PartialEq for NoEq { fn eq(&self, o: &Self) -> bool { self.0 == o.0 } }
const DC: D = D(1);
const NC: NoEq = NoEq(1);
fn m(d: D, n: NoEq) {
    match d { DC => {}, _ => {} }
    match n { NC => {}, _ => {} }
}
fn main() {}
