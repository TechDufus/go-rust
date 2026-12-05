// Regions through fields of struct parameters with several lifetimes and
// pushes into a by-value Vec parameter: a value whose region is unrelated
// to the place's is a region error.
struct Ref<'a, 'b> {
    a: &'a u32,
    b: &'b u32,
}
struct One<'a> {
    x: &'a u32,
}
fn assign_field(mut x: Ref, y: Ref) {
    x.b = y.b;
}
fn own_field(mut x: Ref) {
    x.a = x.b;
}
fn from_param(mut y: Ref, x: &u32) {
    y.b = x;
}
fn push_owned(mut x: Vec<One>, y: One) {
    x.push(y);
}
// fine: matching named regions, a bound relating them, reads into locals
fn named<'a, 'b>(mut x: Ref<'a, 'b>, y: Ref<'a, 'b>) {
    x.b = y.b;
    x.a = y.a;
}
fn bounded<'a, 'b: 'a>(mut x: Ref<'a, 'a>, y: Ref<'b, 'b>) {
    x.a = y.b;
}
fn push_named<'a>(mut x: Vec<One<'a>>, y: One<'a>) {
    x.push(y);
}
fn read(x: Ref) -> u32 {
    let b = x.b;
    *b + *x.a
}
fn main() {}
