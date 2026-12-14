// Option of a thin non-null pointer (&T, Box<T>, Rc<T>, fn) is the bare
// pointer (rustc's niche layout): sizes, linked lists, map removal of boxed
// values, comparisons, transmute to the address.
use std::collections::HashMap;
use std::mem::size_of;
use std::rc::Rc;

struct Node {
    v: u32,
    next: Option<Box<Node>>,
}

fn add(a: u32) -> u32 {
    a + 1
}

fn main() {
    println!("{} {} {} {}", size_of::<Option<&u32>>(), size_of::<Option<Box<u8>>>(), size_of::<Option<fn(u32) -> u32>>(), size_of::<Option<Rc<u8>>>());
    let mut list = Node { v: 1, next: Some(Box::new(Node { v: 2, next: None })) };
    list.next.as_mut().unwrap().next = Some(Box::new(Node { v: 3, next: None }));
    let mut cur = Some(&list);
    let mut sum = 0;
    while let Some(n) = cur {
        sum += n.v;
        cur = n.next.as_deref();
    }
    println!("{}", sum);
    let f: Option<fn(u32) -> u32> = Some(add);
    println!("{:?}", f.map(|g| g(4)));
    let mut m: HashMap<u32, Box<String>> = HashMap::new();
    m.insert(1, Box::new("one".to_string()));
    println!("{:?} {:?}", m.remove(&1), m.remove(&2));
    let a: Option<&u32> = Some(&5);
    let b: Option<&u32> = Some(&5);
    let c: Option<&u32> = None;
    println!("{} {} {:?}", a == b, a == c, a.cmp(&c));
    let r = Rc::new(9u8);
    let o = Some(r.clone());
    println!("{:?} {}", o, Rc::strong_count(&r));
    let none: Option<&u8> = None;
    println!("{:?} {}", none, none.is_none());
    let x = 7u64;
    let p: Option<&u64> = Some(&x);
    let raw: usize = unsafe { std::mem::transmute(p) };
    println!("{}", raw == &x as *const u64 as usize);
}
