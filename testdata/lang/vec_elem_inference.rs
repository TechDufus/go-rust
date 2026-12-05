// The element type of an empty Vec comes from a later push, and decides
// which impl a method call made before the push dispatches to.
trait Which {
    fn which(&self) -> &'static str;
}
impl Which for Vec<u32> {
    fn which(&self) -> &'static str {
        "u32"
    }
}
impl Which for Vec<i64> {
    fn which(&self) -> &'static str {
        "i64"
    }
}
impl Which for Vec<String> {
    fn which(&self) -> &'static str {
        "String"
    }
}

fn main() {
    let mut a = Vec::new();
    let wa = a.which();
    a.push(1u32);
    let mut b: Vec<_> = Vec::new();
    let wb = b.which();
    b.push(-1i64);
    let mut c = Vec::new();
    let wc = c.which();
    c.push(String::from("s"));
    println!("{} {} {} {:?} {:?} {:?}", wa, wb, wc, a, b, c);
}
