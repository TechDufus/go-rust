pub trait Rand: Default + Sized {
    fn rand() -> Self { Default::default() }
}
impl Rand for i32 {}
fn main() {
    let a: i32 = Rand::rand();
    let f: fn() -> i32 = Rand::rand;
    let b: i32 = <i32 as Default>::default();
    let g: fn() -> i32 = Default::default;
    println!("{} {} {} {}", a, f(), b, g());
}
