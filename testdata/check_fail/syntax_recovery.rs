//~ E0308 noncode:1
struct S {
    a: u8,
}
fn broken() {
    let x = (1, 2).;
}
fn main() {
    let _: usize = "";
    let s = S { a: 1 };
    let _: bool = s.a;
}
