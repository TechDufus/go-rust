// The value of a limit crate attribute must be a non-negative integer that
// fits. A bad `type_length_limit` is reported with the other errors; a bad
// `recursion_limit` stops rustc before anything else.
#![type_length_limit = "999999999999999999999999"]
#![allow(unused)]
fn main() {
    let x: u8 = "a";
}
