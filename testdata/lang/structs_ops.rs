use std::ops::{Add, Mul, Neg, Sub, AddAssign, Index};

#[derive(Debug, Clone, Copy, PartialEq, Default)]
struct V2 {
    x: f64,
    y: f64,
}

impl Add for V2 {
    type Output = V2;
    fn add(self, o: V2) -> V2 {
        V2 { x: self.x + o.x, y: self.y + o.y }
    }
}

impl Sub for V2 {
    type Output = V2;
    fn sub(self, o: V2) -> V2 {
        V2 { x: self.x - o.x, y: self.y - o.y }
    }
}

impl Mul<f64> for V2 {
    type Output = V2;
    fn mul(self, k: f64) -> V2 {
        V2 { x: self.x * k, y: self.y * k }
    }
}

impl Neg for V2 {
    type Output = V2;
    fn neg(self) -> V2 {
        V2 { x: -self.x, y: -self.y }
    }
}

impl AddAssign for V2 {
    fn add_assign(&mut self, o: V2) {
        self.x += o.x;
        self.y += o.y;
    }
}

struct Matrix {
    data: Vec<f64>,
    cols: usize,
}

impl Index<(usize, usize)> for Matrix {
    type Output = f64;
    fn index(&self, (r, c): (usize, usize)) -> &f64 {
        &self.data[r * self.cols + c]
    }
}

#[derive(Debug, PartialEq, Eq, PartialOrd, Ord, Clone)]
struct Version(u32, u32, u32);

#[derive(Debug, Default)]
struct Config {
    name: String,
    retries: u32,
    verbose: bool,
}

fn main() {
    let a = V2 { x: 1.0, y: 2.0 };
    let b = V2 { x: 0.5, y: -1.0 };
    println!("{:?}", a + b);
    println!("{:?}", a - b);
    println!("{:?}", a * 3.0);
    println!("{:?}", -a);
    let mut c = V2::default();
    c += a;
    c += a;
    println!("{:?} {}", c, c == V2 { x: 2.0, y: 4.0 });
    let m = Matrix { data: vec![1.0, 2.0, 3.0, 4.0, 5.0, 6.0], cols: 3 };
    println!("{}", m[(1, 2)]);
    let mut vs = vec![Version(1, 2, 3), Version(1, 0, 9), Version(0, 9, 9)];
    vs.sort();
    println!("{:?}", vs);
    println!("{}", Version(2, 0, 0) > Version(1, 9, 9));
    let cfg = Config { name: "x".into(), ..Default::default() };
    println!("{:?}", cfg);
    let cfg2 = Config { retries: 3, ..cfg };
    println!("{} {} {}", cfg2.name, cfg2.retries, cfg2.verbose);
    let mut p = (1, 2);
    p.0 += 10;
    let (ref mut q, _) = p;
    *q += 1;
    println!("{:?}", p);
}
