// Assigning through a ManuallyDrop (`*m = S(2)`) drops the old inner value;
// replacing the whole ManuallyDrop (or a union holding one) does not.
use std::mem::ManuallyDrop;

struct S(u8);
impl Drop for S {
    fn drop(&mut self) {
        println!("drop S{}", self.0);
    }
}
union U {
    a: ManuallyDrop<S>,
}
impl Drop for U {
    fn drop(&mut self) {
        println!("drop U");
    }
}

fn main() {
    let mut m = ManuallyDrop::new(S(1));
    *m = S(2);
    println!("inner {}", m.0);
    m = ManuallyDrop::new(S(3));
    println!("inner {}", m.0);
    unsafe {
        let mut u = U { a: ManuallyDrop::new(S(4)) };
        u = U { a: ManuallyDrop::new(S(5)) };
        *u.a = S(6);
        println!("field {}", u.a.0);
    }
    unsafe { ManuallyDrop::drop(&mut m) };
    println!("end");
}
