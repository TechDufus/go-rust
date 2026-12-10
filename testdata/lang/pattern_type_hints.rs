// A destructuring let names its type (`let Foo::<i32>(a, b) = Default::default()`,
// nested `let Y { y: X { x } }`); brace patterns on Option / Result variants
// (`None::<u8> { .. }`, `Some { 0: v }`) test and bind like tuple patterns.
#[derive(Default, Debug)]
pub struct Foo<T>(T, T);
trait Tr {
    type U;
}
impl<T> Tr for Foo<T> {
    type U = T;
}
struct Wrapper<T> {
    value: T,
}
#[derive(Default, Debug)]
struct X {
    x: usize,
}
#[derive(Default, Debug)]
struct Y<T> {
    y: T,
}
fn main() {
    let Foo::<i32>(a, b) = Default::default();
    println!("{} {}", a, b);
    let Y { y: X { x } } = Default::default();
    println!("{}", x);
    let w = Wrapper { value: Foo(10u8, 11u8) };
    match w {
        Wrapper::<Foo<u8>> { value: Foo(10, 11) } => println!("a"),
        crate::Wrapper::<<Foo<_> as Tr>::U> { value: Foo::<u8>(11, 16) } => println!("b"),
        _ => println!("c"),
    }
    if let None::<u8> = Some(8) {
        println!("d");
    }
    if let None::<u8> { .. } = Some(8) {
        println!("e");
    }
    if let Option::None::<u8> { .. } = Some(8) {
        println!("f");
    }
    if let Some { 0: v } = Some(3) {
        println!("g {}", v);
    }
    if let Ok::<i32, ()> { 0: ref r } = Ok(5) {
        println!("h {}", r);
    }
}
