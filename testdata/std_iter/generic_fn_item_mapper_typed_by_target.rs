// A generic fn item as the mapper (`.map(conv)`, `.map(pick)`) whose T only
// the collect target fixes, and `s.parse().ok().unwrap()` returned as T.
use std::any::Any;
use std::str::FromStr;

fn conv<T: FromStr>(s: &str) -> T {
    s.parse().ok().unwrap()
}

fn pick<T: Any + Clone>(v: &Box<dyn Any>) -> T {
    v.downcast_ref::<T>().unwrap().clone()
}

fn main() {
    let v: Vec<u32> = ["1", "22", "333"].into_iter().map(conv).collect();
    println!("{:?}", v);
    let w: Vec<f64> = vec!["1.5", "2.25"].into_iter().map(conv).collect();
    println!("{:?}", w);
    let items: Vec<Box<dyn Any>> = vec![Box::new(String::from("x")), Box::new(String::from("y"))];
    let s: Vec<String> = items.iter().map(pick).collect();
    println!("{:?}", s);
}
