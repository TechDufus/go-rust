use std::ops::AddAssign;

struct Custom(u32);
impl AddAssign<u32> for Custom {
    fn add_assign(&mut self, x: u32) {
        self.0 += x;
    }
}
struct W<T>(T);

fn main() {
    let mut log = vec![];
    let mut c = W(Custom(1));
    { log.push("lhs"); c }.0 += { log.push("rhs"); 2 };
    let mut n = W(0u32);
    { log.push("lhs"); n }.0 += { log.push("rhs"); 2 };
    let mut s = W(String::new());
    { log.push("lhs"); s }.0 += { log.push("rhs"); "x" };
    println!("{:?}", log);
}
