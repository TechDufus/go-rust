mod geometry {
    pub const UNIT: f64 = 1.0;

    pub mod shapes {
        use super::UNIT;

        #[derive(Debug)]
        pub struct Rect {
            pub w: f64,
            pub h: f64,
        }

        impl Rect {
            pub fn unit() -> Self {
                Rect { w: UNIT, h: UNIT }
            }
            pub fn area(&self) -> f64 {
                self.w * self.h
            }
        }
    }

    pub fn double(r: &shapes::Rect) -> shapes::Rect {
        shapes::Rect { w: r.w * 2.0, h: r.h * 2.0 }
    }
}

use geometry::shapes::Rect;

static GREETING: &str = "hi";
const LIMIT: usize = 3;
static mut COUNTER: u32 = 0;

fn bump() -> u32 {
    unsafe {
        COUNTER += 1;
        COUNTER
    }
}

struct Circle;
impl Circle {
    const SIDES: u32 = 0;
}

trait HasId {
    const ID: u32;
    fn id(&self) -> u32 {
        Self::ID
    }
}
struct A;
struct B;
impl HasId for A {
    const ID: u32 = 1;
}
impl HasId for B {
    const ID: u32 = 2;
}

fn main() {
    let r = Rect::unit();
    let d = geometry::double(&r);
    println!("{:?} {}", d, d.area());
    println!("{} {}", GREETING, LIMIT);
    bump();
    bump();
    println!("{}", bump());
    println!("{}", Circle::SIDES);
    println!("{} {}", A.id(), B.id());
    println!("{}", <B as HasId>::ID);
    let arr = [0u8; LIMIT];
    println!("{:?}", arr);
}
