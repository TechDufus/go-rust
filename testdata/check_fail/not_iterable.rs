//~ E0277
fn main() {
    for _c in "asdf" {}
    let mut v = vec![1];
    for _ in &mut &mut v {}
    let mut a = [0u8; 1];
    for _ in &mut &mut a {}
    let s = String::new();
    for _ in s {}
    for _ in 5u8 {}
}
// fine: the std ways to iterate the same values
fn fine(mut v: Vec<u8>, mut a: [u8; 1], s: &str) {
    for _ in s.chars() {}
    for _ in s.bytes() {}
    for _ in &v {}
    for _ in &mut v {}
    for _ in &mut a {}
    let mut it = v.iter();
    for _ in &mut it {}
    for _ in v {}
}
