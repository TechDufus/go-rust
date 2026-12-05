//~ E0277 E0308 E0369
fn main() {
    let a: i32 = 1;
    let b: u8 = 2;
    let f: f64 = 1.0;
    let _ = a + b;
    let _ = 1 + 1.0;
    let _ = a + 1.0;
    let _ = f + 1;
    let _ = a + f;
    let _ = a * true;
    let _ = 'c' + 1;
    let _ = a + "x";
    let _ = 2.0 % 1;
}
