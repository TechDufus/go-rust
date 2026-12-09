// Raw and fn pointers format with Debug as their address: `0x..` (null:
// `0x0`), alone and inside aggregates.
fn f() {}
fn main() {
    let a = 5i32;
    let p = &a as *const i32;
    let s = format!("{:?}", p);
    println!("{} {}", s.starts_with("0x"), s.len() > 3);
    let n: *const u8 = std::ptr::null();
    println!("{:?}", n);
    let q = [p, p];
    let t = format!("{:?}", q);
    println!("{}", t == format!("[{:?}, {:?}]", p, p));
    let fp = f as fn();
    println!("{}", format!("{:?}", fp).starts_with("0x"));
}
