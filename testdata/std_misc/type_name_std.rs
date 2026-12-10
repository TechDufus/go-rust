// std::any::type_name names std types by their defining path.
use std::any::type_name;
use std::cell::{Cell, RefCell};
use std::rc::Rc;
fn main() {
    println!("{}", type_name::<String>());
    println!("{}", type_name::<Vec<u8>>());
    println!("{}", type_name::<Option<Result<i32, String>>>());
    println!("{}", type_name::<Box<[u8; 3]>>());
    println!("{}", type_name::<Rc<RefCell<Cell<u8>>>>());
    println!("{}", type_name::<&'static str>());
    println!("{}", type_name::<(u8, &mut i64)>());
    println!("{}", type_name::<(f32,)>());
    println!("{}", type_name::<()>());
    println!("{}", type_name::<&[u16]>());
}
