use std::cell::RefCell;
use std::rc::{Rc, Weak};

#[derive(Debug)]
struct Node {
    value: i32,
    parent: RefCell<Weak<Node>>,
    children: RefCell<Vec<Rc<Node>>>,
}

impl Drop for Node {
    fn drop(&mut self) {
        println!("drop node {}", self.value);
    }
}

fn node(value: i32) -> Rc<Node> {
    Rc::new(Node {
        value,
        parent: RefCell::new(Weak::new()),
        children: RefCell::new(vec![]),
    })
}

fn main() {
    let leaf = node(3);
    println!("leaf parent = {:?}", leaf.parent.borrow().upgrade().map(|p| p.value));
    println!("leaf strong = {}, weak = {}", Rc::strong_count(&leaf), Rc::weak_count(&leaf));

    {
        let branch = node(5);
        branch.children.borrow_mut().push(Rc::clone(&leaf));
        *leaf.parent.borrow_mut() = Rc::downgrade(&branch);

        println!("branch strong = {}, weak = {}", Rc::strong_count(&branch), Rc::weak_count(&branch));
        println!("leaf strong = {}, weak = {}", Rc::strong_count(&leaf), Rc::weak_count(&leaf));
        println!("leaf parent = {:?}", leaf.parent.borrow().upgrade().map(|p| p.value));
        let kids: Vec<i32> = branch.children.borrow().iter().map(|c| c.value).collect();
        println!("kids = {:?}", kids);
    }

    println!("leaf parent after scope = {:?}", leaf.parent.borrow().upgrade().map(|p| p.value));
    println!("leaf strong = {}, weak = {}", Rc::strong_count(&leaf), Rc::weak_count(&leaf));

    let w: Weak<i32> = Weak::new();
    println!("{:?} {}", w.upgrade(), w.strong_count());
    let rc = Rc::new(10);
    let w1 = Rc::downgrade(&rc);
    let w2 = w1.clone();
    println!("{} {} {}", Rc::weak_count(&rc), w1.strong_count(), w2.weak_count());
    println!("{}", w1.ptr_eq(&w2));
    println!("{:?}", w1);
    drop(rc);
    println!("{:?} {}", w2.upgrade(), w1.strong_count());

    let shared = Rc::new(RefCell::new(vec![1]));
    let a = Rc::clone(&shared);
    let b = Rc::clone(&shared);
    a.borrow_mut().push(2);
    b.borrow_mut().push(3);
    println!("{:?} strong={}", shared.borrow(), Rc::strong_count(&shared));
    drop(a);
    println!("strong={}", Rc::strong_count(&shared));
    drop(b);
    println!("strong={}", Rc::strong_count(&shared));
    println!("end");
}
