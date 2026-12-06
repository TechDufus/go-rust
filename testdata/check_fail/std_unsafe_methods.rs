// Calls of std unsafe inherent methods and associated functions outside
// unsafe code (E0133).
fn main() {
    let mut v: Vec<u8> = Vec::new();
    v.set_len(0);
    let x = [1u8, 2];
    let _ = x.get_unchecked(0);
    let _ = Some(1).unwrap_unchecked();
    let _ = String::from_utf8_unchecked(vec![]);
    let _ = (&mut v).set_len(0);
    let _ = 1u8.unchecked_add(1);
    // fine
    unsafe { v.set_len(0); }
    let _ = v.get(0);
}
