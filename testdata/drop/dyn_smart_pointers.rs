// `Rc<dyn Trait>` / `Arc<dyn Trait>` keep a strong count: clones share the
// value, strong_count sees them, and the last drop runs the value's Drop.
// `Box<dyn Trait>` drops its value at scope end, and a temporary borrowed by
// `let r = &tmp as &Holder<[D]>;` lives as long as r.
use std::rc::Rc;
use std::sync::Arc;

struct D(u8);
impl Drop for D {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}
trait T {
    fn id(&self) -> u8;
}
impl T for D {
    fn id(&self) -> u8 {
        self.0
    }
}
struct Holder<X: ?Sized>(X);

fn main() {
    {
        let _a: Rc<dyn Send> = Rc::new(D(1));
    }
    {
        let a: Rc<dyn T> = Rc::new(D(2));
        let b = a.clone();
        let c = Rc::clone(&b);
        println!("{} {} {}", a.id(), c.id(), Rc::strong_count(&b));
        drop(a);
        println!("after a {}", Rc::strong_count(&c));
        drop(b);
        println!("after b");
    }
    {
        let _c: Arc<dyn T + Send + Sync> = Arc::new(D(3));
    }
    {
        let _d: Box<dyn T> = Box::new(D(4));
        let e: Box<dyn T> = Box::new(D(5));
        println!("{}", e.id());
    }
    {
        let h = &Holder([D(6), D(7)]) as &Holder<[D]>;
        println!("held {}", h.0.len());
    }
    println!("end");
}
