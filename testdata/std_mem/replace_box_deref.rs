// mem::replace(&mut boxed, T) where the expected type is T: the &mut Box<T>
// deref-coerces (regex-syntax Hir::drop's explicit stack).
use std::mem;

#[derive(Debug)]
enum Kind {
    Empty,
    Lit(u8),
    Rep(Rep),
    Concat(Vec<Node>),
}

#[derive(Debug)]
struct Rep {
    sub: Box<Node>,
}

#[derive(Debug)]
struct Node {
    kind: Kind,
}

impl Node {
    fn empty() -> Node {
        Node { kind: Kind::Empty }
    }
}

fn flatten(root: Node) -> Vec<u8> {
    let mut out = vec![];
    let mut stack = vec![root];
    while let Some(mut expr) = stack.pop() {
        match expr.kind {
            Kind::Empty => {}
            Kind::Lit(b) => out.push(b),
            Kind::Rep(ref mut x) => {
                stack.push(mem::replace(&mut x.sub, Node::empty()));
            }
            Kind::Concat(ref mut x) => {
                stack.extend(x.drain(..).rev());
            }
        }
    }
    out
}

fn main() {
    let n = Node {
        kind: Kind::Concat(vec![
            Node { kind: Kind::Lit(1) },
            Node { kind: Kind::Rep(Rep { sub: Box::new(Node { kind: Kind::Lit(2) }) }) },
            Node { kind: Kind::Lit(3) },
        ]),
    };
    println!("{:?}", flatten(n));
    let mut b = Box::new(5u32);
    let old = mem::replace(&mut b, Box::new(6));
    println!("{} {}", old, b);
    let mut r = Rep { sub: Box::new(Node { kind: Kind::Lit(9) }) };
    let taken: Node = mem::replace(&mut r.sub, Node::empty());
    println!("{:?} {:?}", taken, r);
}
