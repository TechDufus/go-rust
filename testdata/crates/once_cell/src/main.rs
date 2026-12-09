use once_cell::sync::{Lazy, OnceCell};
use once_cell::unsync;
use std::collections::HashMap;

static TABLE: Lazy<HashMap<u32, &'static str>> = Lazy::new(|| {
    let mut m = HashMap::new();
    m.insert(1, "one");
    m.insert(2, "two");
    m
});

static CELL: OnceCell<String> = OnceCell::new();

fn main() {
    println!("{:?} {:?}", TABLE.get(&1), TABLE.get(&3));
    println!("{:?}", CELL.get());
    println!("{}", CELL.get_or_init(|| "first".to_string()));
    println!("{}", CELL.get_or_init(|| "second".to_string()));
    println!("{:?}", CELL.set("third".to_string()));
    let u: unsync::OnceCell<Vec<u8>> = unsync::OnceCell::new();
    u.get_or_init(|| vec![1, 2]);
    println!("{:?}", u.get());
    let lazy = unsync::Lazy::new(|| 6 * 7);
    println!("{}", *lazy);
    let mut c = OnceCell::new();
    c.set(5u8).unwrap();
    *c.get_mut().unwrap() += 1;
    println!("{:?} {:?}", c.take(), c.get());
}
