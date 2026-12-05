use std::cell::RefCell;

fn main() {
    let c = RefCell::new("x".to_string());
    {
        let a = c.borrow_mut();
        println!("first borrow: {}", a);
    }
    let _shared = c.borrow();
    println!("holding shared borrow");
    let _again = c.borrow_mut();
    println!("unreachable");
}
