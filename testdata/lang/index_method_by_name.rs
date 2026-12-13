// Index::index / IndexMut::index_mut called by name on std collections
// (tokio's mpsc block `self.0.index(index)` over an array), ranges included.
use std::cell::UnsafeCell;
use std::collections::HashMap;
use std::ops::{Index, IndexMut};

struct Values<T>([UnsafeCell<T>; 4]);

impl<T> Index<usize> for Values<T> {
    type Output = UnsafeCell<T>;
    fn index(&self, index: usize) -> &Self::Output {
        self.0.index(index)
    }
}

fn main() {
    let v = Values([UnsafeCell::new(1u32), UnsafeCell::new(2), UnsafeCell::new(3), UnsafeCell::new(4)]);
    unsafe { *v[2].get() += 10 };
    println!("{}", unsafe { *v.index(2).get() });
    let mut a = vec![1, 2, 3, 4, 5];
    *a.index_mut(1) = 20;
    println!("{:?} {:?} {}", a.index(1..3), a.as_slice().index(..2), a.index(4));
    let s = String::from("hello");
    println!("{}", s.index(1..4));
    let mut m = HashMap::new();
    m.insert("k", 7);
    println!("{}", m.index("k"));
}
