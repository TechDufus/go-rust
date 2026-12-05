//~ E0503
fn g(x: i32) -> i32 { x }
fn main() {
    let mut a = 1;
    let r = &mut a;
    println!("{}", g(a)); // E0503: a is used by value
    *r += 1;
    let mut b = 1;
    let s = &mut b;
    let _ = g(b).pow(2); // E0503
    *s += 1;
}
