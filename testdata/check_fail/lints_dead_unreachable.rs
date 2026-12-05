//~ noncode:7
#![deny(unused, while_true)]
#![allow(unused_imports)]

fn dead() {}
struct Never;
const C: u8 = 1;
pub fn public_unused() {}
fn used() {}
#[allow(dead_code)]
fn allowed() {}
struct S;
impl S {
    fn method_unused(&self) {}
}
enum E { A }
// Not judged by gorust (rustc reports them): recursion as the only use,
// and unused variables in a function with unreachable code.

fn main() {
    let _y = 2;
    #[allow(unused_variables)]
    let z = 3;
    used();
    let _s = S;
    while true {
        break;
    }
    return;
    let after = 4;
}
