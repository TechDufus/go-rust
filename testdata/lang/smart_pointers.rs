use std::rc::Rc;
use std::cell::{RefCell, Cell};

#[derive(Debug)]
struct Node {
    val: i32,
    children: Vec<Rc<RefCell<Node>>>,
}

fn sum(n: &Rc<RefCell<Node>>) -> i32 {
    let node = n.borrow();
    node.val + node.children.iter().map(|c| sum(c)).sum::<i32>()
}

fn main() {
    let leaf = Rc::new(RefCell::new(Node { val: 3, children: vec![] }));
    let root = Rc::new(RefCell::new(Node { val: 1, children: vec![leaf.clone()] }));
    println!("{}", Rc::strong_count(&leaf));
    leaf.borrow_mut().val = 10;
    println!("{}", sum(&root));
    let shared = Rc::new(vec![1, 2, 3]);
    let s2 = Rc::clone(&shared);
    println!("{} {:?}", Rc::strong_count(&shared), s2);
    let c = Cell::new(5);
    c.set(c.get() + 1);
    println!("{}", c.get());
    let data = RefCell::new(vec![1]);
    data.borrow_mut().push(2);
    println!("{:?} {}", data.borrow(), data.borrow().len());
    let b = Box::new(41);
    println!("{}", *b + 1);
    let mut bx = Box::new(vec![1]);
    bx.push(2);
    println!("{:?}", bx);
    let list: Option<Box<(i32, Option<Box<(i32, Option<Box<(i32, ())>>)>>)>> = None;
    println!("{}", list.is_none());
}
