//~ E0308
struct W<T> { v: T }
impl<T> W<T> {
    fn get(&self) -> &T { &self.v }
    fn put(&mut self, v: T) { self.v = v; }
}
fn take_u8(_: u8) {}
fn id<T>(x: T) -> T { x }
fn later() {
    let mut x = 5;
    take_u8(x);
    let y: i64 = x;
}
fn generic() {
    let a = id(3u8);
    let b: String = a;
}
fn methods() {
    let mut w = W { v: 1u32 };
    w.put("s");
    let r: &u64 = w.get();
}
fn options() {
    let o = Some(1u8);
    let s: Option<String> = o;
    let v = o.unwrap();
}
fn branches(c: bool) -> u8 {
    let x = if c { 1u8 } else { 2u16 };
    let mut acc = 0;
    acc += 1u16;
    match c { true => 1u8, false => "no" }
}
fn closures() {
    let f = |x: u8| x + 1;
    let n: char = f(2);
}
fn fine(c: bool) {
    let s = String::from("a");
    let r: &str = &s;
    let v = vec![1, 2, 3];
    let sl: &[i32] = &v;
    let b: Box<dyn Fn()> = Box::new(|| {});
    let n = if c { 1 } else { 2 };
    let m: u64 = n;
    let p = if c { panic!() } else { 5u8 };
    let _ = (r, sl, b, m, p);
    let mut out = Vec::new();
    out.push(1u8);
    let w = W { v: vec![1u8] };
    let x: &Vec<u8> = w.get();
    let _ = x;
}
fn main() {}
