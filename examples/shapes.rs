use std::collections::HashMap;
use std::fmt;

#[derive(Debug, Clone, PartialEq)]
enum Shape {
    Circle { r: f64 },
    Rect { w: f64, h: f64 },
}

impl Shape {
    fn area(&self) -> f64 {
        match self {
            Shape::Circle { r } => std::f64::consts::PI * r * r,
            Shape::Rect { w, h } => w * h,
        }
    }
}

impl fmt::Display for Shape {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        match self {
            Shape::Circle { r } => write!(f, "circle(r={r})"),
            Shape::Rect { w, h } => write!(f, "rect({w}x{h})"),
        }
    }
}

fn main() {
    let shapes = vec![
        Shape::Circle { r: 1.5 },
        Shape::Rect { w: 2.0, h: 3.0 },
        Shape::Circle { r: 0.5 },
    ];
    let mut by_kind: HashMap<&str, Vec<&Shape>> = HashMap::new();
    for s in &shapes {
        let kind = if matches!(s, Shape::Circle { .. }) { "circle" } else { "rect" };
        by_kind.entry(kind).or_default().push(s);
    }
    let total: f64 = shapes.iter().map(Shape::area).sum();
    for s in &shapes {
        println!("{s:<14} area {:>6.2}", s.area());
    }
    println!("circles: {}, total area: {total:.2}", by_kind["circle"].len());
}
