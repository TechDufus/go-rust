#[derive(Debug)]
struct Node<T> {
    val: T,
    left: Option<Box<Node<T>>>,
    right: Option<Box<Node<T>>>,
}

#[derive(Debug)]
struct Tree<T> {
    root: Option<Box<Node<T>>>,
    size: usize,
}

impl<T: PartialOrd + Copy + std::fmt::Debug> Tree<T> {
    fn new() -> Self { Tree { root: None, size: 0 } }

    fn insert(&mut self, v: T) {
        let mut cur = &mut self.root;
        while let Some(node) = cur {
            if v < node.val {
                cur = &mut node.left;
            } else {
                cur = &mut node.right;
            }
        }
        *cur = Some(Box::new(Node { val: v, left: None, right: None }));
        self.size += 1;
    }

    fn contains(&self, v: T) -> bool {
        let mut cur = &self.root;
        while let Some(node) = cur {
            if v == node.val { return true; }
            cur = if v < node.val { &node.left } else { &node.right };
        }
        false
    }

    fn inorder(&self) -> Vec<T> {
        fn walk<T: Copy>(n: &Option<Box<Node<T>>>, out: &mut Vec<T>) {
            if let Some(b) = n {
                walk(&b.left, out);
                out.push(b.val);
                walk(&b.right, out);
            }
        }
        let mut out = Vec::new();
        walk(&self.root, &mut out);
        out
    }

    fn height(&self) -> usize {
        fn h<T>(n: &Option<Box<Node<T>>>) -> usize {
            match n {
                None => 0,
                Some(b) => 1 + h(&b.left).max(h(&b.right)),
            }
        }
        h(&self.root)
    }
}

enum List {
    Cons(i32, Box<List>),
    Nil,
}

use List::{Cons, Nil};

impl List {
    fn sum(&self) -> i32 {
        match self {
            Cons(v, rest) => v + rest.sum(),
            Nil => 0,
        }
    }
}

fn main() {
    let mut t = Tree::new();
    for v in [50, 30, 70, 20, 40, 60, 80, 35] {
        t.insert(v);
    }
    println!("{:?}", t.inorder());
    println!("{} {} {}", t.size, t.contains(35), t.contains(36));
    println!("height {}", t.height());
    let l = Cons(1, Box::new(Cons(2, Box::new(Cons(3, Box::new(Nil))))));
    println!("{}", l.sum());
    let mut small = Tree::new();
    small.insert(2.5);
    small.insert(1.0);
    println!("{:?}", small.root.as_ref().map(|n| n.val));
    println!("{:?}", small.root.as_ref().unwrap().left.as_ref().unwrap().val);
}
