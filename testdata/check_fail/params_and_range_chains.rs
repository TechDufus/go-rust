// Parameters need a type (anonymous ones are only for edition 2015 trait
// methods), and ranges are non-associative (`1..2..3`).
fn a(x) {}
trait T {
    fn f(i32);
    fn g(&self, x: u8);
}
fn b() {
    let _r = 1..2..3;
}
fn c() {
    let _r = ..1..2;
}
// fine
fn d(_x: u8, (_a, _b): (u8, u8)) {
    let _r = (1..2)..(3..4);
    let _s = ..(1..2);
    let v = [1, 2, 3];
    let _t = &v[1..];
    let _u = (..);
}
fn main() {}
