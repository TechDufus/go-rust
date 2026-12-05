//~ E0716
use std::collections::HashMap;
struct S {
    v: Vec<u8>,
}
impl S {
    fn get(&self) -> &Vec<u8> {
        &self.v
    }
    fn len(&self) -> usize {
        self.v.len()
    }
}
fn make() -> S {
    S { v: vec![1] }
}
fn id<T>(x: T) -> T {
    x
}
fn main() {
    let a = String::from("x").as_str();
    println!("{}", a);
    let b = vec![1, 2].iter();
    println!("{:?}", b);
    let c = make().get();
    println!("{:?}", c);
    let n = make().len();
    println!("{}", n);
    let mut v = Vec::new();
    v.push(&id('x'));
    println!("{:?}", v);
    let mut m = HashMap::new();
    m.insert(1, &String::new());
    println!("{:?}", m);
    let o: Option<&String> = None;
    let d = o.unwrap_or(&String::new());
    println!("{}", d);
    let e = "abc".trim();
    println!("{}", e);
    let s = String::from("y");
    let f = s.as_str();
    println!("{}", f);
    let g = String::from("z").len();
    println!("{}", g);
    let mut w = Vec::new();
    w.push(&String::new());
}
