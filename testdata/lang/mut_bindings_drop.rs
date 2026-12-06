struct D(u8);
impl Drop for D {
    fn drop(&mut self) { println!("drop {}", self.0); }
}
fn main() {
    {
        let (mut a, b) = (D(1), D(2));
        a.0 += 10;
        println!("inner {} {}", a.0, b.0);
    }
    {
        let t = (D(3), D(4));
        let (mut x, _y) = t;
        x.0 += 10;
        println!("moved {}", x.0);
    }
    match Some(D(5)) {
        Some(mut d) => { d.0 += 10; println!("arm {}", d.0); }
        None => {}
    }
    let v = vec![D(6), D(7)];
    for mut d in v { d.0 += 10; println!("loop {}", d.0); }
    println!("end");
}
