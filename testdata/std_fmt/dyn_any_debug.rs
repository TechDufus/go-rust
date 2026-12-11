// `{:?}` of a boxed `dyn Any` trait object (std's opaque Debug impl).
use std::any::Any;

fn boxed() -> Box<dyn Any + 'static> {
    Box::new(1)
}

fn main() {
    println!("{:?}", boxed());
    let s: Box<dyn Any + Send> = Box::new("x");
    println!("{:?}", s);
    println!("[{:?}]", vec![boxed(), Box::new(2.5)].len());
}
