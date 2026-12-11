// A trait function named as a value (`FromStr::from_str`, `Default::default`,
// `Shape::area`) typed by the wanted fn pointer or by `map`'s closure slot.
use std::num::ParseIntError;
use std::str::FromStr;

trait Shape {
    fn area(&self) -> u32;
}
struct Sq(u32);
impl Shape for Sq {
    fn area(&self) -> u32 {
        self.0 * self.0
    }
}

fn apply(f: fn(&str) -> Result<u16, ParseIntError>, s: &str) -> Result<u16, ParseIntError> {
    f(s)
}

fn main() {
    let f: fn(&str) -> Result<u16, ParseIntError> = FromStr::from_str;
    println!("{:?} {}", f("42"), f("x").is_err());
    println!("{:?}", apply(std::str::FromStr::from_str, "7"));
    let d: fn() -> u8 = Default::default;
    println!("{}", d());
    let a: fn(&Sq) -> u32 = Shape::area;
    println!("{}", a(&Sq(3)));
    let v: Vec<u32> = [Sq(1), Sq(2)].iter().map(Shape::area).collect();
    println!("{:?}", v);
}
