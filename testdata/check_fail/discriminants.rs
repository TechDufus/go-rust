//~ E0308
const CONSTANT: i32 = 3;
const SMALL: u8 = 1;
struct S;
const NOT_INT: S = S;
enum A {
    X = 1i64,
    Y = CONSTANT,
    Z = 5,
    W = -1,
    V = NOT_INT,
}
#[repr(u8)]
enum B {
    P = SMALL,
    Q = 0_i8,
    R = 3,
}
#[repr(i8)]
enum C {
    Neg = -3,
    U = 0u8,
}
fn main() {}
