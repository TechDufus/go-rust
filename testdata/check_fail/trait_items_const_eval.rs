//~ E0046 E0080
trait Shape {
    const SIDES: u32;
    type Unit;
    fn area(&self) -> f64;
    fn name(&self) -> &'static str {
        "shape"
    }
}
struct Sq;
impl Shape for Sq { // E0046: missing SIDES, Unit, area
}
struct Tri;
impl Shape for Tri { // fine: name has a default
    const SIDES: u32 = 3;
    type Unit = f64;
    fn area(&self) -> f64 {
        1.0
    }
}

const OK: u8 = 200 + 55;
const OVER: u8 = 200 + 56; // E0080: overflow
const TABLE: [u32; 3] = [1, 2, 3];
const OOB: u32 = TABLE[3]; // E0080: index out of bounds
const _: () = assert!(OK == 255); // fine
const _: () = assert!(OK == 0); // E0080: assertion failed
static S: i32 = 10 / (OK as i32 - 255); // E0080: division by zero
const fn spin() -> u32 {
    let mut n = 0;
    while n < 1000 {
        n += 1;
    }
    n
}
const SPUN: u32 = spin(); // fine

fn main() {
    let _ = (Tri.area(), OVER, OOB, S, SPUN);
}
