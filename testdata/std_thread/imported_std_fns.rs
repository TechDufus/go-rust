// Std functions called through a `use` of their path (`channel()`,
// `swap(..)`, `replace(..)`), channel element types inferred from the
// values later sent, and `mem::zeroed`.
use std::mem::{replace, swap};
use std::sync::mpsc::channel;
use std::thread;

#[derive(Debug, PartialEq)]
enum Tag {
    A,
    B(i32),
}

#[derive(Debug)]
struct Foo {
    i: i32,
    c: char,
}

fn foo(i: i32, c: char) -> Foo {
    Foo { i, c }
}

fn main() {
    let (tx, rx) = channel();
    tx.send(foo(42, 'c')).unwrap();
    let got = rx.recv().unwrap();
    println!("{:?} {} {}", got, got.i, got.c);

    let (tx, rx) = channel();
    tx.send(Tag::A).unwrap();
    tx.send(Tag::B(10)).unwrap();
    println!("{:?} {:?}", rx.recv().unwrap(), rx.recv().unwrap());

    let (tx, rx) = channel::<Box<i32>>();
    let h = thread::spawn(move || {
        tx.send(Box::new(7)).unwrap();
    });
    h.join().unwrap();
    println!("{}", rx.recv().unwrap());

    let mut a = String::from("a");
    let mut b = String::from("b");
    swap(&mut a, &mut b);
    let old = replace(&mut a, String::from("z"));
    println!("{} {} {}", a, b, old);

    let z: (u64, [u8; 3]) = unsafe { std::mem::zeroed() };
    let w = unsafe { std::mem::zeroed::<i32>() };
    println!("{:?} {}", z, w);
}
