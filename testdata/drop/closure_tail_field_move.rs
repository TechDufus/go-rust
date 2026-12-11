// A closure whose value is a field of its parameter (`|o: Outer| o.inner`)
// moves that field out: the parameter's rest drops, the field does not drop
// twice (proc-macro2's `streams.map(|stream| stream.inner)`).
use std::rc::Rc;

struct Inner {
    rc: Rc<Vec<i32>>,
}
impl Drop for Inner {
    fn drop(&mut self) {
        println!("drop Inner strong={}", Rc::strong_count(&self.rc));
    }
}

struct Outer {
    inner: Inner,
    tag: u8,
}

fn plain(o: Outer) -> Inner {
    o.inner
}

fn main() {
    let rc = Rc::new(vec![1]);
    let mk = || Outer { inner: Inner { rc: Rc::clone(&rc) }, tag: 1 };
    let a = plain(mk());
    println!("A {}", Rc::strong_count(&rc));
    let f = |o: Outer| o.inner;
    let b = f(mk());
    println!("B {}", Rc::strong_count(&rc));
    let g = |o: Outer| {
        let x = o.inner;
        x
    };
    let c = g(mk());
    println!("C {}", Rc::strong_count(&rc));
    let rc2 = Rc::clone(&rc);
    let h = move |o: Outer| (o.inner, rc2.len());
    let d = h(mk());
    println!("D {} {}", d.1, d.0.rc.len());
    drop((a, b, c));
}
