//~ E0121 E0282
fn a(x: _) {}
fn b(x: _, y: Vec<_>) -> u8 { 0 }
fn c(x: _) -> _ { x }
fn d(x: u8) -> (_, _) { (x, x) }
struct S;
impl S { fn m(&self, v: _) -> _ { 1 } }
fn main() {}
