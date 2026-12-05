//~ E0599
use std::fmt;

struct Plain;
#[derive(Clone, PartialEq)]
struct Derived;
struct Shown;
impl fmt::Display for Shown {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        write!(f, "s")
    }
}

fn main() {
    let p = Plain;
    let _ = p.clone(); // E0599
    let _ = p.eq(&Plain); // E0599
    let _ = p.to_string(); // E0599
    let d = Derived;
    let _ = d.clone();
    let _ = d.eq(&Derived);
    let _ = d.cmp(&Derived); // E0599
    let s = Shown;
    let _ = s.to_string();
    let _ = 5.max(3);
    let r = &p;
    let _: &Plain = r.clone(); // fine: clones the reference
}
