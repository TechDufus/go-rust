struct G<'a, T, const N: usize>(&'a [T; N]);
fn order<'a>(_: G<u8, 'a, 3>) {}
fn order2<'a>(_: G<'a, 3, u8>) {}
struct D {
    s: String,
    n: u8,
}
impl Drop for D {
    fn drop(&mut self) {}
}
fn take(d: D) -> String {
    d.s
}
fn take2(d: D) {
    let D { s, .. } = d;
    let _ = s;
}
trait One {
    fn go(&self) {}
}
trait Two {
    fn go(&self) {}
}
impl One for u8 {}
impl Two for u8 {}
fn under<T: Into<&'_ u8>>(_: T) {}
fn noname<T>(_: T) where T: AsRef<&u8> {}
// fine: arguments in declaration order, elided lifetimes, Copy fields and
// borrows out of Drop types, fn pointers and Fn sugar in bounds, a method
// only one trait in scope provides
fn ordered(_: G<'_, u8, 3>, _: G<u8, 3>) {}
fn copies(d: &D) -> u8 {
    let D { ref s, n } = *d;
    let _ = s;
    n + d.n
}
fn sugar<F: Fn(&u8) -> &u8>(_: F) {}
fn ptr<T>(_: T) where T: PartialEq<fn(&i32)> {}
trait Solo {
    fn solo(&self) {}
}
impl Solo for u8 {}
fn main() {
    1u8.go();
    1u8.solo();
    let _ = take(D { s: String::new(), n: 0 });
}
// fine: `_` (also parenthesized) may stand for a const argument
struct Arr<const N: usize>;
fn infer_const() {
    let _: Arr<_> = Arr::<1>;
    let _: Arr<(_)> = Arr::<1>;
}
