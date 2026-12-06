// Syntax error recovery that keeps the item, as rustc does: `;` between
// struct fields (the struct is still defined and checked), and an
// inclusive range pattern without an end (E0586, read as `X..`).
struct Foo {
    foo: i32;
    bar: u8,
}
union Bar {
    foo: i32;
}
fn a() {
    let _ = Foo { foo: "", bar: 1 };
}
fn b(x: u8) {
    if let 0..= = x {}
    if let 0... = x {}
    const X: u8 = 0;
    match x {
        X..= => {}
        _ => {}
    }
}
// fine
fn c(x: u8) {
    if let 0..=5 = x {}
    if let 3.. = x {}
}
fn main() {}
