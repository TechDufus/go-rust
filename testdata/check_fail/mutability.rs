//~ E0384 E0596 E0594
struct P {
    x: i32,
}

impl P {
    fn bump(&mut self) {
        self.x += 1;
    }
}

fn read(p: &P) -> i32 {
    p.x
}

fn main() {
    let n = 1;
    n = 2; // E0384
    let v: Vec<i32> = Vec::new();
    v.push(n); // E0596
    let p = P { x: 0 };
    p.bump(); // E0596
    let r = &p;
    r.x = 3; // E0594
    let q = &mut n; // E0596
    println!("{} {} {:?}", read(&p), q, v);
}
