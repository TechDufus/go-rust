// `{:?}` of a `&dyn Any` (or `&(dyn Any + Send)`) prints `Any { .. }`, like a
// `Box<dyn Any>`, and downcasts still see the value.
use std::any::Any;

fn show(a: &dyn Any) -> String {
    format!("{:?}", a)
}

fn main() {
    let x = 5i32;
    let a: &dyn Any = &x;
    println!("{:?} {}", a, show(&"s"));
    let b: Box<dyn Any> = Box::new(1u8);
    println!("{:?}", b);
    println!("{} {:?}", a.is::<i32>(), a.downcast_ref::<i32>());
    println!("{:?}", b.downcast_ref::<u8>());
    let s: &(dyn Any + Send) = &String::from("x");
    println!("{:?} {} {}", s, s.is::<String>(), _untyped());
}
fn _untyped() -> bool {
    let a: &dyn Any = &7;
    a.is::<i32>()
}
