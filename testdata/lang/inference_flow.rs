// Types inferred from context rather than from the value itself.
use std::borrow::Cow;
use std::collections::{HashMap, VecDeque};

trait Named {
    fn new(name: &'static str) -> Self;
}
#[derive(Debug, PartialEq, Eq, Hash)]
struct N(&'static str);
impl Named for N {
    fn new(name: &'static str) -> N {
        N(name)
    }
}

struct X {
    x: usize,
}
impl Default for X {
    fn default() -> X {
        X { x: 42 }
    }
}
struct Y<T> {
    y: T,
}
impl<T: Default> Default for Y<T> {
    fn default() -> Y<T> {
        Y { y: Default::default() }
    }
}

fn same<T: PartialEq + std::fmt::Debug>(a: T, b: T) -> bool {
    a == b
}

fn main() {
    // Element types of collections type `Self`-returning constructors.
    let mut m: HashMap<N, N> = HashMap::new();
    m.insert(Named::new("k"), Named::new("v"));
    let mut d: VecDeque<N> = VecDeque::new();
    d.push_back(Named::new("d"));
    let mut v: Vec<N> = Vec::new();
    v.push(Named::new("e"));
    println!("{:?} {:?} {:?}", m.get(&N("k")), d, v);

    // A nested struct pattern types the initializer.
    let Y { y: X { x } } = Default::default();
    println!("{}", x);

    // The first argument's type fixes T for the second.
    println!("{}", same(N("a"), Named::new("a")));

    // Cow equality.
    let a: Cow<'static, str> = Cow::Owned("foo".to_string());
    let b: Cow<'static, str> = Cow::Borrowed("foo");
    println!("{} {} {} {}", a == b, a == "foo", a == *"foo", a == String::from("foo"));
}
