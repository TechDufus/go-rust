use std::ops::AddAssign;

struct Custom(u32);
impl AddAssign<u32> for Custom {
    fn add_assign(&mut self, x: u32) {
        self.0 += x;
    }
}
struct W<T>(T);

// In generic code `+=` is an AddAssign call even when T is a primitive, so
// the place is evaluated first.
fn generic<T: AddAssign + Default>(log: &mut Vec<&'static str>) {
    let mut g: W<T> = W(T::default());
    { log.push("lhs"); g }.0 += { log.push("rhs"); T::default() };
}

fn main() {
    let mut log = vec![];
    let mut c = W(Custom(1));
    { log.push("lhs"); c }.0 += { log.push("rhs"); 2 };
    let mut n = W(0u32);
    { log.push("lhs"); n }.0 += { log.push("rhs"); 2 };
    let mut s = W(String::new());
    { log.push("lhs"); s }.0 += { log.push("rhs"); "x" };
    generic::<i32>(&mut log);
    println!("{:?}", log);
}
