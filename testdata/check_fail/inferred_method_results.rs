//~ E0599 E0308
// Results of method calls typed by the inference pass: a missing method on
// a chained result, mismatched std method results.
struct E;
impl E { fn bar(&self) -> &E { self } }
fn main() {
    let e = E;
    e.bar().bar().foo();
    let v = vec![1u8, 2];
    let s: String = v.iter().count();
    let n = v.len();
    let _: bool = n;
    // fine
    let _: usize = v.iter().count();
    let _ = e.bar().bar();
    let _: &str = "a b".split(' ').next().unwrap();
}
