//~ E0659
mod moon {
    pub fn foo() {}
    pub struct S {}
}
mod earth {
    pub fn foo() {}
    pub struct S {}
}
mod collider {
    pub use crate::moon::*;
    pub use crate::earth::*;
}
mod a {
    pub enum Token {}
}
mod b {
    use crate::a::*;
    pub enum Token {}
}

// fine: the same item through two globs, and a name only one glob sees
mod same {
    pub use crate::moon::foo;
}
mod hidden {
    #[allow(dead_code)]
    struct Token;
    pub fn only_here() {}
}
mod g1 {
    pub use crate::moon::*;
    pub use crate::same::*;
    pub use crate::hidden::*;
    pub use crate::a::*;
}

use a::*;
use b::*;

fn ambiguous(_: Token) {}

fn uses() {
    collider::foo();
    use collider::S;
    let _s = S {};
}

fn fine(x: u8) {
    g1::foo();
    g1::only_here();
    let _t: Option<g1::Token> = None;
    let _ = x;
    {
        // an explicit item shadows the globs
        struct Token;
        let _ = Token;
    }
}

mod m {
    pub fn f() {}
}
mod n {
    pub fn f() {}
}
fn patterns() {
    use m::*;
    use n::*;
    let v = 1u8;
    match v {
        f => {}
    }
    match v {
        mut f => {
            f += 1; // fine: `mut` makes a fresh binding
            let _ = f;
        }
    }
}

fn main() {
    ambiguous;
    uses();
    fine(1);
    patterns();
}
