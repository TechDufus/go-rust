use std::fmt;

trait Shape {
    fn area(&self) -> f64;
    fn name(&self) -> String {
        String::from("shape")
    }
    fn describe(&self) -> String {
        format!("{} with area {:.2}", self.name(), self.area())
    }
}

struct Circle {
    r: f64,
}
struct Square {
    side: f64,
}

impl Shape for Circle {
    fn area(&self) -> f64 {
        std::f64::consts::PI * self.r * self.r
    }
    fn name(&self) -> String {
        "circle".to_string()
    }
}

impl Shape for Square {
    fn area(&self) -> f64 {
        self.side * self.side
    }
}

impl fmt::Display for Square {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        write!(f, "Square({})", self.side)
    }
}

fn total_area(shapes: &[Box<dyn Shape>]) -> f64 {
    shapes.iter().map(|s| s.area()).sum()
}

fn largest<T: PartialOrd + Copy>(items: &[T]) -> T {
    let mut best = items[0];
    for &it in items {
        if it > best {
            best = it;
        }
    }
    best
}

struct Pair<T> {
    a: T,
    b: T,
}

impl<T: PartialOrd + fmt::Display> Pair<T> {
    fn new(a: T, b: T) -> Self {
        Pair { a, b }
    }
    fn cmp_display(&self) {
        if self.a >= self.b {
            println!("The largest member is a = {}", self.a);
        } else {
            println!("The largest member is b = {}", self.b);
        }
    }
}

fn print_all<T>(items: Vec<T>)
where
    T: fmt::Display,
{
    for i in items {
        print!("[{}]", i);
    }
    println!();
}

fn main() {
    let shapes: Vec<Box<dyn Shape>> = vec![Box::new(Circle { r: 1.5 }), Box::new(Square { side: 2.0 })];
    for s in shapes.iter() {
        println!("{}", s.describe());
    }
    println!("total {:.3}", total_area(&shapes));
    println!("{}", Square { side: 3.0 });
    println!("{}", largest(&[3, 9, 2, 7]));
    println!("{}", largest(&[1.5, 0.2]));
    println!("{}", largest(&['x', 'b', 'z']));
    Pair::new(3, 10).cmp_display();
    Pair::new("zeta", "alpha").cmp_display();
    print_all(vec![1, 2, 3]);
    print_all(vec!["a", "b"]);
}
