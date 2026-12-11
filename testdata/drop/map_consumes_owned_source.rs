// `.map(f)` over an owned source (`iter::once(x)`, `vec.into_iter()`) moves
// each item into f: the source does not drop them again, and `count()` over
// an owned Vec drops its items as it consumes them.
use std::iter;
use std::rc::Rc;

struct Inner {
    rc: Rc<Vec<i32>>,
}
impl Drop for Inner {
    fn drop(&mut self) {
        println!("drop Inner strong={}", Rc::strong_count(&self.rc));
    }
}
impl Clone for Inner {
    fn clone(&self) -> Self {
        Inner { rc: Rc::clone(&self.rc) }
    }
}
#[derive(Clone)]
struct Outer {
    inner: Inner,
    tag: u8,
}

fn take_all<I: IntoIterator<Item = Inner>>(it: I) -> usize {
    it.into_iter().count()
}

fn main() {
    let a = Outer { inner: Inner { rc: Rc::new(vec![1]) }, tag: 0 };
    println!("1");
    let v: Vec<Inner> = iter::once(a.clone()).map(|s| s.inner).collect();
    println!("2 {}", Rc::strong_count(&a.inner.rc));
    drop(v);
    println!("3");
    let w: Vec<Inner> = vec![a.clone()].into_iter().map(|s| s.inner).collect();
    println!("4 {}", Rc::strong_count(&a.inner.rc));
    drop(w);
    println!("5");
    let n = take_all(iter::once(a.clone()).map(|s| s.inner));
    println!("6 {} {}", n, Rc::strong_count(&a.inner.rc));
}
