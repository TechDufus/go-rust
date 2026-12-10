// `mem::swap(self, &mut guard)`: the guard's `&mut` deref-coerces (DerefMut)
// to `&mut Self`, so the swap exchanges the guarded value, which the guard's
// drop then sees.
use std::mem;
use std::ops::{Deref, DerefMut};

struct Guard<T, F: FnMut(&mut T)> {
    value: T,
    f: F,
}
impl<T, F: FnMut(&mut T)> Deref for Guard<T, F> {
    type Target = T;
    fn deref(&self) -> &T {
        &self.value
    }
}
impl<T, F: FnMut(&mut T)> DerefMut for Guard<T, F> {
    fn deref_mut(&mut self) -> &mut T {
        &mut self.value
    }
}
impl<T, F: FnMut(&mut T)> Drop for Guard<T, F> {
    fn drop(&mut self) {
        (self.f)(&mut self.value);
    }
}

struct Inner {
    n: usize,
    items: Vec<u32>,
}

impl Inner {
    fn replace_with(&mut self, other: Inner) {
        let mut g = Guard { value: other, f: |t: &mut Inner| println!("old {:?} {}", t.items, t.n) };
        mem::swap(self, &mut g);
    }
}

fn main() {
    let mut t = Inner { n: 3, items: vec![1] };
    t.replace_with(Inner { n: 1, items: vec![7, 8] });
    println!("{:?} {}", t.items, t.n);
    let mut a = String::from("a");
    let mut b = Guard { value: String::from("b"), f: |s: &mut String| println!("guard holds {}", s) };
    mem::swap(&mut a, &mut b);
    println!("{}", a);
}
