//~ E0277
trait Shape {
    fn area(&self) -> f64;
}

struct Bad {
    name: str, // E0277: only the last field may be unsized
    n: i32,
}

struct Tail {
    n: i32,
    data: [u8], // allowed: last field
}

enum E {
    A(str), // E0277: enum fields must be sized
}

fn take(s: str) {} // E0277
fn give() -> [u8] { // E0277
    loop {}
}

struct W<T: ?Sized>(Box<T>);
struct Plain<T>(T);

fn main() {
    let v: Vec<str>; // E0277
    let a: [[u8]; 2]; // E0277
    let ok: &[u8] = &[1, 2];
    let w: W<dyn Shape>; // allowed: ?Sized parameter
    let p: Plain<dyn Shape>; // E0277
    let b: Box<dyn Shape>;
    let _ = ok;
}
