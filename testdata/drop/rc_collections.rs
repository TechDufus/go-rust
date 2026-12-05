// Rc drops its value when the last strong reference goes; containers drop
// their elements in order; recursive structures tear down head first.
use std::cell::RefCell;
use std::collections::{BTreeMap, HashMap, VecDeque};
use std::rc::{Rc, Weak};

struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

struct Node {
    name: &'static str,
    next: Option<Box<Node>>,
}
impl Drop for Node {
    fn drop(&mut self) {
        println!("drop node {}", self.name);
    }
}

struct Parent {
    name: &'static str,
    children: RefCell<Vec<Rc<Child>>>,
}
struct Child {
    name: &'static str,
    parent: RefCell<Weak<Parent>>,
}
impl Drop for Parent {
    fn drop(&mut self) {
        println!("drop parent {}", self.name);
    }
}
impl Drop for Child {
    fn drop(&mut self) {
        println!("drop child {}", self.name);
    }
}

fn main() {
    println!("== rc last reference");
    {
        let a = Rc::new(N("shared"));
        let b = Rc::clone(&a);
        println!("count {}", Rc::strong_count(&a));
        drop(a);
        println!("dropped first handle, count {}", Rc::strong_count(&b));
        drop(b);
        println!("dropped last handle");
    }

    println!("== rc in struct and vec");
    {
        let shared = Rc::new(N("in-vec"));
        let v = vec![Rc::clone(&shared), Rc::clone(&shared), shared];
        println!("vec len {}", v.len());
    }

    println!("== weak does not own");
    {
        let strong = Rc::new(N("weak-target"));
        let weak = Rc::downgrade(&strong);
        println!("upgrade some {}", weak.upgrade().is_some());
        drop(strong);
        println!("upgrade none {}", weak.upgrade().is_none());
    }

    println!("== parent child cycle broken by weak");
    {
        let parent = Rc::new(Parent { name: "parent", children: RefCell::new(vec![]) });
        let child = Rc::new(Child { name: "child", parent: RefCell::new(Weak::new()) });
        *child.parent.borrow_mut() = Rc::downgrade(&parent);
        parent.children.borrow_mut().push(Rc::clone(&child));
        println!("parent strong {} child strong {}", Rc::strong_count(&parent), Rc::strong_count(&child));
    }

    println!("== linked list");
    {
        let _list = Node {
            name: "n1",
            next: Some(Box::new(Node { name: "n2", next: Some(Box::new(Node { name: "n3", next: None })) })),
        };
    }

    println!("== hashmap and btreemap");
    {
        let mut m = HashMap::new();
        m.insert(1, N("map-one"));
        let old = m.insert(1, N("map-one-b"));
        println!("replaced {}", old.is_some());
        drop(old);
        m.remove(&1);
        println!("removed");
        m.insert(2, N("map-two"));
        let mut t = BTreeMap::new();
        t.insert(3, N("bt-three"));
        t.insert(1, N("bt-one"));
        t.insert(2, N("bt-two"));
        println!("end of block");
    }

    println!("== deque");
    {
        let mut d = VecDeque::new();
        d.push_back(N("dq-back"));
        d.push_front(N("dq-front"));
        let f = d.pop_front();
        println!("popped {}", f.as_ref().map(|n| n.0).unwrap_or("-"));
    }

    println!("== option box");
    {
        let mut slot: Option<Box<N>> = Some(Box::new(N("slot1")));
        slot = Some(Box::new(N("slot2")));
        println!("replaced slot");
        if let Some(b) = slot.take() {
            println!("took {}", b.0);
        }
        println!("after take");
    }

    println!("== refcell contents");
    {
        let cell = RefCell::new(N("cell1"));
        *cell.borrow_mut() = N("cell2");
        println!("assigned through refcell");
        let old = cell.replace(N("cell3"));
        println!("replaced {}", old.0);
    }
    println!("== done");
}
