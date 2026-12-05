//~ E0599
use std::ops::Deref;
fn main() {
    let x = Some(1i32);
    let _ = x.cloned();
    let y: Result<String, ()> = Ok(String::new());
    let _ = y.copied();
    let z = 5;
    z.push(1);
    // fine: reference payloads, typed numbers
    let v = vec![1u8];
    let _ = v.first().cloned();
    let _ = v.iter().next().copied();
    let r: Result<&u8, ()> = Ok(&1);
    let _ = r.copied();
    let n = 5u32;
    let _ = n.pow(2) + 1i64.count_ones();
    let _ = 2.0f32.floor();
    let _ = (&0).deref();
}
