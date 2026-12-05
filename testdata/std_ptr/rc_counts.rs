use std::rc::{Rc, Weak};
use std::cell::RefCell;

#[derive(Debug)]
struct Noisy(&'static str);

impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

#[derive(Debug)]
enum List {
    Cons(i32, Rc<List>),
    Nil,
}
use List::{Cons, Nil};

fn consume(r: Rc<String>) -> usize {
    println!("in consume: {}", Rc::strong_count(&r));
    Rc::strong_count(&r) * 10
}

struct Owner {
    name: String,
    gadgets: RefCell<Vec<Weak<Gadget>>>,
}

struct Gadget {
    id: i32,
    owner: Rc<Owner>,
}

fn main() {
    let a = Rc::new(Cons(5, Rc::new(Cons(10, Rc::new(Nil)))));
    println!("count after creating a = {}", Rc::strong_count(&a));
    let b = Cons(3, Rc::clone(&a));
    println!("count after creating b = {}", Rc::strong_count(&a));
    {
        let c = Cons(4, Rc::clone(&a));
        println!("count after creating c = {}", Rc::strong_count(&a));
        let _ = &c;
    }
    println!("count after c goes out of scope = {}", Rc::strong_count(&a));
    drop(b);
    println!("count after drop(b) = {}", Rc::strong_count(&a));

    let s = Rc::new("hello".to_string());
    let s2 = s.clone();
    println!("{} {}", Rc::strong_count(&s), Rc::weak_count(&s));
    println!("consume -> {}", consume(s2));
    println!("after consume: {}", Rc::strong_count(&s));
    println!("ptr_eq: {}", Rc::ptr_eq(&s, &s.clone()));

    let w = Rc::downgrade(&s);
    println!("weak count {} strong {}", Rc::weak_count(&s), Rc::strong_count(&s));
    println!("upgrade: {:?}", w.upgrade());
    drop(s);
    println!("upgrade after drop: {:?}", w.upgrade());

    let n1 = Rc::new(Noisy("one"));
    let n2 = Rc::clone(&n1);
    println!("n1 count {}", Rc::strong_count(&n1));
    drop(n1);
    println!("dropped n1 handle, count {}", Rc::strong_count(&n2));
    drop(n2);
    println!("dropped all");

    let owner = Rc::new(Owner { name: "Gizmo".to_string(), gadgets: RefCell::new(vec![]) });
    let g1 = Rc::new(Gadget { id: 1, owner: Rc::clone(&owner) });
    let g2 = Rc::new(Gadget { id: 2, owner: Rc::clone(&owner) });
    owner.gadgets.borrow_mut().push(Rc::downgrade(&g1));
    owner.gadgets.borrow_mut().push(Rc::downgrade(&g2));
    for g in owner.gadgets.borrow().iter() {
        let g = g.upgrade().unwrap();
        println!("Gadget {} owned by {}", g.id, g.owner.name);
    }
    println!("owner strong {} weak {}", Rc::strong_count(&owner), Rc::weak_count(&owner));
    drop(g2);
    let alive = owner.gadgets.borrow().iter().filter(|w| w.upgrade().is_some()).count();
    println!("alive gadgets: {}", alive);
    println!("owner strong {}", Rc::strong_count(&owner));

    let mut shared = Rc::new(vec![1, 2, 3]);
    let other = Rc::clone(&shared);
    Rc::make_mut(&mut shared).push(4);
    println!("{:?} {:?}", shared, other);
    println!("{} {}", Rc::strong_count(&shared), Rc::strong_count(&other));
    match Rc::try_unwrap(other) {
        Ok(v) => println!("unwrapped {:?}", v),
        Err(_) => println!("still shared"),
    }
    let x = Rc::new(7);
    let y = Rc::clone(&x);
    println!("{:?}", Rc::try_unwrap(x));
    println!("{}", *y + 1);
    println!("{}", Rc::get_mut(&mut Rc::new(3)).is_some());
}
