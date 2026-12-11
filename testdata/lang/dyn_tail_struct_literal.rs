// A struct literal whose `?Sized` tail is built straight as a trait object
// (`tail: Box::new(1)` wanted as `dyn Debug`) keeps its field order and
// records the tail's concrete layout (rust#112048).
use std::fmt::Debug;

#[derive(Debug)]
struct GcNode<T: ?Sized> {
    gets_swapped_with_next: usize,
    next: Option<&'static GcNode<dyn Debug>>,
    tail: T,
}

fn main() {
    let node: Box<GcNode<dyn Debug>> = Box::new(GcNode {
        gets_swapped_with_next: 42,
        next: None,
        tail: Box::new(1),
    });
    println!("{} {}", node.gets_swapped_with_next, node.next.is_none());
    println!("{:?}", &node.tail);
    let s: Box<GcNode<dyn Debug>> = Box::new(GcNode { gets_swapped_with_next: 7, next: None, tail: String::from("hi") });
    println!("{:?} {}", &s.tail, s.gets_swapped_with_next);
}
