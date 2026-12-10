// Option / Result as_deref and as_deref_mut borrow the payload through Deref:
// String as &str, Vec<T> as &[T] / &mut [T], Box<T> as &T, a user Deref impl.
use std::ops::Deref;
struct W(Vec<u8>);
impl Deref for W {
    type Target = [u8];
    fn deref(&self) -> &[u8] {
        &self.0
    }
}
fn main() {
    let a: Option<String> = Some("hi".to_string());
    let b: Option<String> = None;
    println!("{:?} {:?}", a.as_deref(), b.as_deref());
    let v: Option<Vec<i32>> = Some(vec![1, 2]);
    println!("{:?}", v.as_deref().map(|s| s.len()));
    let bx: Option<Box<u32>> = Some(Box::new(7));
    println!("{:?}", bx.as_deref());
    let r: Result<String, i32> = Ok("ok".into());
    let e: Result<String, i32> = Err(3);
    println!("{:?} {:?}", r.as_deref(), e.as_deref());
    let mut m: Option<Vec<u8>> = Some(vec![1, 2]);
    if let Some(s) = m.as_deref_mut() {
        s[0] = 5;
    }
    println!("{:?}", m);
    let w = Some(W(vec![9, 8]));
    println!("{:?}", w.as_deref());
    match a.as_deref() {
        Some("hi") => println!("matched"),
        _ => println!("no"),
    }
}
