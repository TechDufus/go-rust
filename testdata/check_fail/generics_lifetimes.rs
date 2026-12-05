//~ E0107 E0106
struct Pair<A, B>(A, B);
struct Plain;
struct Holder<'a>(&'a str);
type Alias<'a> = &'a u8;
trait Tr<T> {}

struct Bad1 {
    p: Plain<u8>, // E0107: takes 0 generic arguments
}
struct Bad2 {
    s: &str, // E0106: fields cannot elide
}
type Bad3 = &u32; // E0106
fn f1(p: Pair<u8>) {} // E0107: takes at least 2
fn f2(x: Pair) {} // E0107: missing generics
impl Tr for Plain {} // E0107: missing generics for trait
fn g() {}
fn none() -> &str { // E0106: no input lifetime
    "x"
}
fn two(a: &str, b: &str) -> &str { // E0106: two input lifetimes
    a
}
// fine: one input lifetime position, including hidden ones
fn one(a: &str) -> &str { a }
fn hidden(h: Holder) -> &str { h.0 }
fn aliased(a: Alias) -> &u8 { a }
struct S;
impl S {
    fn by_ref(&self, a: &str, b: &str) -> &str { a } // fine: &self
}

fn main() {
    g::<u8>(); // E0107: function takes 0
    let _ = (one("a"), two("a", "b"), none(), hidden(Holder("h")), aliased(&1));
}
