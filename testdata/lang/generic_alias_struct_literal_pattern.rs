// Struct literals and patterns through a generic alias
// (`type S4<U> = S3<U, char>`): the alias's fixed argument is kept, the free
// one comes from the fields, a turbofish on the literal, or a later pattern.
use std::mem;

#[derive(Debug)]
struct S3<U, V> {
    x: U,
    y: V,
}
type S4<U> = S3<U, char>;
type Wide<U> = S3<u64, U>;

fn main() {
    let s = S4 { x: 4, y: 'a' };
    match s {
        S4::<u8> { x, y } => println!("{} {} {}", x, y, mem::size_of_val(&x)),
    }
    let t = S4::<u16> { x: 5, y: 'b' };
    println!("{:?} {}", t, mem::size_of_val(&t.x));
    let w = Wide { x: 1, y: true };
    println!("{:?} {}", w, mem::size_of_val(&w.x));
    let d = S4 { x: "str", y: 'c' };
    println!("{:?}", d);
}
