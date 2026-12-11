// `let (tx, rx) = channel();` with no turbofish: the element type comes from
// a later use (a send through a generic supertrait default method), and an
// unconstrained integer literal is i32. Qualified trait calls pick the impl by
// the trait's const arguments (`<W as T<1>>::l()`).
use std::sync::mpsc::{channel, Sender};

trait Foo: Send + Sized + 'static {
    fn foo(self, tx: Sender<Self>) {
        tx.send(self).unwrap();
    }
}
impl<T: Send + 'static> Foo for T {}

trait T<const A: usize> {
    fn l() -> usize;
}
struct S;
struct W;
impl<const N: usize> T<N> for S {
    fn l() -> usize {
        N * 2
    }
}
impl T<1> for W {
    fn l() -> usize {
        100
    }
}
impl T<2> for W {
    fn l() -> usize {
        200
    }
}

fn main() {
    let (tx, rx) = channel();
    1193182.foo(tx);
    println!("{}", rx.recv().unwrap());
    let (tx2, rx2) = channel();
    tx2.send(String::from("s")).unwrap();
    println!("{}", rx2.recv().unwrap());
    println!("{} {} {} {}", <S as T<5>>::l(), <S as T<7>>::l(), <W as T<1>>::l(), <W as T<2>>::l());
}
