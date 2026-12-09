// A cast is a value, not a place: `&(a as i32)` borrows a temporary copy,
// so a later write to a does not show through the reference.
struct A(u32);
impl Drop for A {
    fn drop(&mut self) {
        self.0 = 0;
    }
}
fn issue_36936() -> u32 {
    let a = &(A(1) as A);
    a.0
}
fn main() {
    let mut a = 0i32;
    let b = &(a as i32);
    a = 1;
    println!("{} {} {}", a, *b, &a as *const i32 == b as *const i32);
    println!("{}", issue_36936());
}
