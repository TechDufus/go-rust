use std::fmt::Display;

trait Animal {
    fn new(name: &str) -> Self where Self: Sized;
    fn name(&self) -> String;
    fn noise(&self) -> String;
    fn talk(&self) -> String {
        format!("{} says {}", self.name(), self.noise())
    }
}

struct Dog { name: String }
struct Sheep { naked: bool, name: String }

impl Animal for Dog {
    fn new(name: &str) -> Dog { Dog { name: name.to_string() } }
    fn name(&self) -> String { self.name.clone() }
    fn noise(&self) -> String { "woof".to_string() }
}

impl Sheep {
    fn shear(&mut self) {
        if self.naked {
            println!("{} is already naked...", self.name());
        } else {
            println!("{} gets a haircut!", self.name);
            self.naked = true;
        }
    }
}

impl Animal for Sheep {
    fn new(name: &str) -> Sheep { Sheep { name: name.to_string(), naked: false } }
    fn name(&self) -> String { self.name.clone() }
    fn noise(&self) -> String {
        if self.naked { "baaah?".to_string() } else { "baaaaah!".to_string() }
    }
    fn talk(&self) -> String {
        format!("{} pauses briefly... {}", self.name, self.noise())
    }
}

fn make<A: Animal>(name: &str) -> A {
    A::new(name)
}

#[derive(Debug, Default, Clone, PartialEq)]
struct Stats { count: u32, total: i64 }

fn zeroed<T: Default>() -> T {
    T::default()
}

trait Summary {
    fn summarize_author(&self) -> String;
    fn summarize(&self) -> String {
        format!("(Read more from {}...)", self.summarize_author())
    }
}

struct Tweet { username: String }
impl Summary for Tweet {
    fn summarize_author(&self) -> String { format!("@{}", self.username) }
}

fn notify(item: &impl Summary) -> String {
    format!("Breaking news! {}", item.summarize())
}

struct Wrapper<T> { items: Vec<T> }

impl<T: Display + Clone> Wrapper<T> {
    fn new() -> Self { Wrapper { items: Vec::new() } }
    fn add(&mut self, t: T) -> &mut Self { self.items.push(t); self }
    fn render(&self) -> String {
        let parts: Vec<String> = self.items.iter().map(|i| format!("<{}>", i)).collect();
        parts.concat()
    }
    fn first(&self) -> Option<T> { self.items.first().cloned() }
}

trait Container {
    type Item;
    fn get(&self, i: usize) -> Option<&Self::Item>;
    fn first(&self) -> Option<&Self::Item> { self.get(0) }
    fn size(&self) -> usize;
}

struct MyVec(Vec<i32>);
impl Container for MyVec {
    type Item = i32;
    fn get(&self, i: usize) -> Option<&i32> { self.0.get(i) }
    fn size(&self) -> usize { self.0.len() }
}

fn describe<C: Container>(c: &C) -> String where C::Item: std::fmt::Debug {
    format!("size={} first={:?}", c.size(), c.first())
}

trait Shape { fn area(&self) -> f64; }
trait Named: Shape { fn name(&self) -> &str; fn info(&self) -> String { format!("{}: {:.1}", self.name(), self.area()) } }
struct Sq(f64);
impl Shape for Sq { fn area(&self) -> f64 { self.0 * self.0 } }
impl Named for Sq { fn name(&self) -> &str { "square" } }

fn main() {
    let d: Dog = make("Rex");
    println!("{}", d.talk());
    let mut s = make::<Sheep>("Dolly");
    println!("{}", s.talk());
    s.shear();
    println!("{}", s.talk());
    s.shear();
    let st: Stats = zeroed();
    println!("{:?}", st);
    let n: i64 = zeroed();
    let f = zeroed::<f64>();
    let b: bool = zeroed();
    println!("{} {} {}", n, f, b);
    println!("{}", notify(&Tweet { username: "rustlang".to_string() }));
    let mut w = Wrapper::new();
    w.add(1).add(2).add(3);
    println!("{} {:?}", w.render(), w.first());
    let mut w2: Wrapper<&str> = Wrapper::new();
    w2.add("a");
    println!("{}", w2.render());
    println!("{}", describe(&MyVec(vec![7, 8])));
    println!("{}", describe(&MyVec(vec![])));
    let shapes: Vec<Box<dyn Named>> = vec![Box::new(Sq(2.0)), Box::new(Sq(1.5))];
    for sh in &shapes {
        println!("{}", sh.info());
    }
    let total: f64 = shapes.iter().map(|s| s.area()).sum();
    println!("{:.2}", total);
}
