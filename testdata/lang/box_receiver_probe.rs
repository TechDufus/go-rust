// Method calls on boxed receivers probe like rustc: an unsuffixed literal
// behind Box::new takes the one integer type whose impls (through the boxes)
// have the method; at each autoderef step a by-value / `self: Box<Self>` /
// typed receiver equal to that step wins (impl for Box<usize> over usize).
mod priority {

pub trait double_priority {
    fn double_priority(self) -> usize;
}

impl double_priority for usize {
    fn double_priority(self) -> usize { self }
}

impl double_priority for Box<usize> {
    fn double_priority(self) -> usize { *self * 2 }
}

pub fn run() {
    let x: Box<_> = Box::new(3);
    println!("{:?}", x.double_priority());
}
}

mod twice {

pub trait double_twice {
    fn double_twice(self: Box<Self>) -> usize;
}

impl double_twice for usize {
    fn double_twice(self: Box<usize>) -> usize { *self * 2 }
}

pub fn run() {
    let x: Box<Box<_>> = Box::new(Box::new(3));
    println!("{:?}", x.double_twice());
}
}

mod once {

pub trait double_once {
    fn double_once(self: Box<Self>) -> usize;
}

impl double_once for usize {
    fn double_once(self: Box<usize>) -> usize { *self * 2 }
}

pub fn run() {
    let x: Box<_> = Box::new(3);
    println!("{:?}", x.double_once());
}
}

mod not_thrice {

pub trait double_not_thrice {
    fn double_not_thrice(self: Box<Self>) -> usize;
}

impl double_not_thrice for Box<usize> {
    fn double_not_thrice(self: Box<Box<usize>>) -> usize { **self * 2 }
}

pub fn run() {
    let x: Box<Box<Box<Box<Box<_>>>>> = Box::new(Box::new(Box::new(Box::new(Box::new(3)))));
    println!("{:?}", x.double_not_thrice());
}
}

mod intermediate {

pub trait Foo {
    fn foo(&self) -> String;
}

impl<T:Foo> Foo for Box<T> {
    fn foo(&self) -> String {
        format!("box {}", (**self).foo())
    }
}

impl Foo for usize {
    fn foo(&self) -> String {
        format!("{}", *self)
    }
}

pub fn run() {
    let x: Box<_> = Box::new(3);
    println!("{:?}", x.foo());
}
}

fn main() {
    priority::run();
    twice::run();
    once::run();
    not_thrice::run();
    intermediate::run();
}
