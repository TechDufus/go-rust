// Trait-object upcasting: `&dyn Sub` / `Box<dyn Sub>` / `Rc<dyn Sub>` (and
// `&*rc`) as a supertrait object, two levels deep; `==` / `!=` on a trait
// object through a `PartialEq<u32>` supertrait (user impl and its provided ne).
use std::fmt::Debug;
use std::rc::Rc;

trait Named: Debug {
    fn name(&self) -> String {
        "anon".to_string()
    }
}
trait Shape: Named + PartialEq<u32> {
    fn area(&self) -> u32;
}
trait Solid: Shape {
    fn volume(&self) -> u32 {
        self.area() * 2
    }
}

#[derive(Debug)]
struct Sq(u32);
impl Named for Sq {
    fn name(&self) -> String {
        format!("sq{}", self.0)
    }
}
impl PartialEq<u32> for Sq {
    fn eq(&self, o: &u32) -> bool {
        self.0 * self.0 == *o
    }
}
impl Shape for Sq {
    fn area(&self) -> u32 {
        self.0 * self.0
    }
}
impl Solid for Sq {}

impl Named for u32 {}
impl Shape for u32 {
    fn area(&self) -> u32 {
        *self
    }
}
impl Solid for u32 {
    fn volume(&self) -> u32 {
        7
    }
}

fn show(n: &dyn Named) -> String {
    format!("{} {:?}", n.name(), n)
}

fn main() {
    let items: Vec<Box<dyn Solid>> = vec![Box::new(Sq(3)), Box::new(5u32)];
    for s in &items {
        let sh: &dyn Shape = s.as_ref();
        let n: &dyn Named = sh;
        println!("{} {} {} {} {}", s.volume(), sh.area(), *sh == 9, *sh != 5, show(n));
    }
    let b: Box<dyn Solid> = Box::new(Sq(2));
    let up: Box<dyn Shape> = b;
    let up2: Box<dyn Named> = up;
    println!("{}", show(&*up2));
    let r: Rc<dyn Solid> = Rc::new(4u32);
    let rs: Rc<dyn Shape> = r.clone();
    println!("{}", rs.area());
    println!("{}", r.volume());
    println!("{}", show(&*rs));
}
