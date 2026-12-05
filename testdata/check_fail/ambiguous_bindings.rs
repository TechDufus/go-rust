//~ E0282
fn a() { let v = &[]; }
fn b() { let x: Option<_> = None; }
fn c() { let (x, ) = (vec![], ); }
fn d() { for i in Vec::new() {} }
fn e() { let v = &vec![]; }
fn f() { let x: Vec<_> = Vec::new(); }
// fine: fixed later
fn g() { let v = &[]; let _: &[u8; 0] = v; }
fn h() { let x: Option<_> = None; let _: Option<u8> = x; }
fn i() { for i in Vec::new() { let _: u8 = i; } }
fn j() { let x: Vec<_> = Vec::new(); let _: Vec<u8> = x; }
fn main() {}
