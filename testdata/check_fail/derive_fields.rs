//~ E0277 E0369 E0204
struct Plain;

#[derive(Clone)]
struct A {
    p: Plain, // E0277: Plain: Clone
}
#[derive(PartialEq)]
struct B(Plain); // E0369: == on Plain
#[derive(PartialEq, Eq)]
struct C {
    f: f64, // E0277: f64: Eq
}
#[derive(Clone, Copy)]
struct D {
    s: String, // E0204: String is not Copy
}
#[derive(Debug)]
enum E {
    X(Plain), // E0277: Plain doesn't implement Debug
}
#[derive(Copy)]
struct F; // E0277: Copy without Clone

#[derive(Clone, Debug, PartialEq)]
struct Fine<T> {
    t: T, // fine: derive bounds T
    v: Vec<T>,
    n: i32,
}
// fine: Option<T> is Default for any T
#[derive(Default)]
struct Opt {
    o: Option<Plain>,
}

fn main() {}
