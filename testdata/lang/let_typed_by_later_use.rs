// Unannotated locals whose type rustc learns only from a later use: an
// untyped `None` filled through `&mut Option<T>` by a generic call, a map
// typed by its later inserts and passed on by value, and a reference to a
// `&str` cast to a raw pointer (`&&str`, not a fat `&str`).
use std::cell::RefCell;
use std::collections::HashMap;

struct S(u8);
impl S {
    fn mutate(&mut self) {
        self.0 += 1;
    }
}

fn call_and_ref<T, F: FnOnce() -> T>(x: &mut Option<T>, f: F) -> &mut T {
    *x = Some(f());
    x.as_mut().unwrap()
}

fn lookup(map: RefCell<HashMap<&'static str, &[u8]>>) -> usize {
    map.borrow().get("one").unwrap().iter().map(|&b| b as usize).sum()
}

fn main() {
    let mut n = None;
    call_and_ref(&mut n, || [S(1), S(5)])[1].mutate();
    let v = n.unwrap();
    println!("{} {}", v[0].0, v[1].0);

    let one = [1, 2, 3];
    let mut map = HashMap::new();
    map.insert("one", &one[..]);
    println!("{}", lookup(RefCell::new(map)));

    let x = &"hello";
    let mut y = x as *const _;
    y = std::ptr::null_mut();
    println!("{}", x.len());
}
