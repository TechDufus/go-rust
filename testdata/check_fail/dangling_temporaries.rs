// dangling_pointers_from_temporaries: `.as_ptr()`/`.as_mut_ptr()` on a
// temporary owning value (String, Vec, CString, Cell, ...) dropped at the end
// of its statement. Inside a call argument the statement is the call's, so
// the pointer is still valid there; a `let` inside the argument's block ends
// it.
#![deny(dangling_pointers_from_temporaries)]
#![allow(unused)]
fn take(_: *const u8) {}
fn string() -> String {
    String::new()
}
fn main() {
    let a = String::new().as_ptr();
    let b = vec![1u8].as_ptr();
    let f = String::from("a").clone().as_ptr();
    let g = (String::new()).as_ptr();
    let k = std::cell::Cell::new(1).as_ptr();
    let l = (string() + "x").as_ptr();
    take({
        let p = string().as_ptr();
        p
    });
    // fine: an argument, a place, a const block, not an owner
    take(String::new().as_ptr());
    take({ string().as_ptr() });
    let s = String::new();
    let d = s.as_ptr();
    let i = [1u8, 2].as_ptr();
    let c = const { String::new() }.as_ptr();
}
