//~ E0308
use std::collections::HashMap;
use std::rc::Rc;
fn main() {
    let mut v = Vec::new();
    v.push(1u8);
    let _: u16 = v[0]; // E0308
    let n: usize = v.len();
    let _: i32 = v.len(); // E0308
    let s = String::from("x");
    let _: &str = s.as_str();
    let _: String = s.trim(); // E0308
    let o = Some(3u8);
    let _: u8 = o.unwrap();
    let _: u32 = o.unwrap_or(1); // E0308
    let _ = o.map(|x| { let y: String = x; y }); // E0308
    let r: Result<u8, String> = Ok(1);
    let _: Option<u8> = r.clone().ok();
    let _: Option<String> = r.ok(); // E0308
    let mut m = HashMap::new();
    m.insert("a", 1u8);
    let _: Option<&u8> = m.get("a");
    let _: Option<u8> = m.get("a"); // E0308
    let a = [1u8, 2, 3];
    let _: bool = a.contains(&1);
    let _: Option<&u8> = a.first();
    let b = Box::new(vec![1u8]);
    let _: usize = b.len();
    let rc = Rc::new(String::new());
    let _: bool = rc.is_empty();
    let mut w: Vec<String> = Vec::with_capacity(n);
    w.push(String::new());
    w.push("x"); // E0308
    w.sort_by(|a, b| a.cmp(b));
    let _ = w.iter().map(|x| x.len()).count();
    let mut vs = vec![3, 1];
    vs.sort_by_key(|k| *k);
    let t: Option<&str> = "ab".strip_prefix('a');
    let _ = t;
}
