//~ E0597
struct A;
fn named<'a>(_p: &'a u32) {
    let x = A;
    let _: &'a A = &x;
}
struct H<'h>(&'h u8);
impl<'h> H<'h> {
    fn m(&self) {
        let y = 3u8;
        let _r: &'h u8 = &y;
    }
}
fn fine<'a>(p: &'a u32) {
    let x = A;
    let _r: &A = &x;
    let _q: &'a u32 = p;
    let f = |v: &u8| -> u8 { let z = *v; let w: &u8 = &z; *w };
    let _ = f(&3);
}
fn run<'a, A: 'a>(x: A, n: u32, r: &'a u32) {
    let _: &'a A = &x;
    let _: &'static u32 = &n;
    let _: &'a u32 = r;
    let _: &u32 = &n;
}
fn main() {}
