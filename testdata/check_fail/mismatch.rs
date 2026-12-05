//~ E0308 E0317
struct S;
struct Bob;
fn a() {
    5
}
fn b() -> isize {
    if true { return 1; }
}
fn c(x: i32) -> i32 {
    let y = x;
    y;
}
fn d() -> usize {
    S
}
fn e() {
    let v: Vec<i32> = Vec::new();
    let _: String = v;
}
fn f(x: &usize) {}
fn g() -> Bob { Bob }
fn main() {
    f(5usize);
    let _: () = g();
    let x: i32 = 1.5;
    let t: (i32, bool) = (1, 2);
}
