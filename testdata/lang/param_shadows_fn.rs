// A local (here a closure parameter) shadows an item of the same name: inside
// `fn f(.., mut f: F)`, `f(x)` calls the parameter.
fn f<F: FnMut(i32) -> i32>(x: i32, mut f: F) -> i32 {
    f(x) + 1
}
fn g<F>((a, b): (i32, i32), mut g: F) -> i32
where
    F: FnMut(i32) -> i32,
{
    g(a) + g(b)
}
fn main() {
    println!("{}", f(2, |v| v * 10));
    println!("{}", g((1, 2), |v| v + 100));
}
