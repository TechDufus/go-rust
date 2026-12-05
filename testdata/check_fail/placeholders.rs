//~ E0121 E0282
struct S { a: _, b: Vec<_> }
enum E { A(_), B { x: [u8; _] } }
type T = _;
const C: _ = 1;
static ST: [i32; _] = [1, 2];
fn f(x: _, y: _) -> _ { 0 }
fn g() -> Option<_> { None::<u8> }
fn h() -> impl Fn(_) { |_: u8| {} }
trait Tr { fn m(&self) -> _; const K: _; }
struct W<T>(T);
impl W<_> {}
fn main() {
    fn inner() -> _ { 5 }
}
