//~ E0080
// Constant evaluation that panics: enum discriminants, array lengths (also
// written by a macro), and const/static initializers that call panic!.
const ONE: usize = 1;
const TWO: usize = 2;
const NEG_128: i8 = -128;
const NEG_NEG_128: i8 = -NEG_128;
enum Test {
    DivZero = 1 / 0,
}
#[repr(u8)]
enum Shift {
    X = (1 << 500),
}
struct Bug([u8; panic!("panic")]);
static S: u64 = { { panic!("foo"); 0 } };
const U: u64 = panic!("foo");
fn main() {
    let _a: [i8; ONE - TWO] = unimplemented!();
    let _ = [false; panic!()];
    // fine: lengths and discriminants that evaluate
    let _b: [u8; ONE + TWO] = [0; 3];
    let _ = [0u8; TWO * 2];
    let _ = Fine::A as u8 + Fine::B as u8 - 3;
    let _ = sized::<4>();
}
// fine: type alias bodies are not checked; generic lengths are not evaluated
#[allow(dead_code)]
type Diverging = [(); panic!()];
fn sized<const N: usize>() -> [u8; N] {
    [0; N]
}
#[repr(u8)]
enum Fine {
    A = 1 + 2,
    B = 255,
}
// the panicking discriminant is reported once, where it panics, also when a
// variant declared before it reads it
#[allow(dead_code)]
enum Nested {
    B = Nested::A as isize + 1,
    A = 1 / 0,
}
// fine: thread_local! initializers run lazily, at run time
thread_local! {
    static LAZY: u8 = None::<u8>.unwrap();
}
