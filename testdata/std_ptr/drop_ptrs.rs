use std::cell::RefCell;
use std::rc::Rc;

struct Loud(&'static str);

impl Drop for Loud {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

trait Speak {
    fn speak(&self) -> String;
}

struct Dog(Loud);
struct Cat(Loud);

impl Speak for Dog {
    fn speak(&self) -> String {
        format!("woof from {}", (self.0).0)
    }
}
impl Speak for Cat {
    fn speak(&self) -> String {
        format!("meow from {}", (self.0).0)
    }
}

struct Holder {
    a: Loud,
    b: Rc<Loud>,
}

fn pass_through(l: Loud) -> Loud {
    println!("pass {}", l.0);
    l
}

fn main() {
    let animals: Vec<Box<dyn Speak>> = vec![Box::new(Dog(Loud("rex"))), Box::new(Cat(Loud("tom")))];
    for a in animals.iter() {
        println!("{}", a.speak());
    }
    drop(animals);
    println!("-- animals gone");

    let shared = Rc::new(Loud("shared"));
    {
        let h = Holder { a: Loud("h.a"), b: Rc::clone(&shared) };
        println!("count {}", Rc::strong_count(&h.b));
        let _ = &h.a;
    }
    println!("count {}", Rc::strong_count(&shared));

    let x = pass_through(Loud("x"));
    let _y = pass_through(Loud("y"));
    drop(x);
    println!("-- x dropped");

    let cell = RefCell::new(Some(Loud("in cell")));
    let taken = cell.borrow_mut().take();
    println!("taken {}", taken.is_some());
    drop(taken);
    println!("cell now {}", cell.borrow().is_none());
    *cell.borrow_mut() = Some(Loud("replacement"));
    cell.replace(None);
    println!("-- replaced");

    let boxed: Box<Loud> = Box::new(Loud("boxed"));
    let unboxed = *boxed;
    println!("unboxed {}", unboxed.0);

    let v = vec![Loud("v1"), Loud("v2")];
    let rc_v = Rc::new(v);
    let rc_v2 = rc_v.clone();
    drop(rc_v);
    println!("v still alive: {}", rc_v2.len());
    println!("-- end of main");
}
