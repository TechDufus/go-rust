// A field name, field pattern, struct literal field or `ref`/`mut` binding
// cannot be a reserved keyword (raw identifiers can).
struct Foo {
    let: i32,
}
struct Bar {
    r#fn: u8,
}
fn a(b: Bar) {
    let Bar { fn: x } = b;
}
fn c() {
    let ref mut loop = 3;
}
fn d() -> Bar {
    Bar { fn: 1 }
}
fn ok(b: Bar) -> Bar {
    let Bar { r#fn } = b;
    let ref mut r#loop = 3;
    Bar { r#fn: r#fn }
}
fn main() {}
