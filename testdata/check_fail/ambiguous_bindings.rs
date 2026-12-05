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
fn k() { let v = &mut vec![]; v.push(1u8); }
fn l() { let (a,) = (Vec::new(),); let _: &[u8] = &a; }
fn takes_vec_u8(_: Vec<u8>) {}
fn m() { let x: Vec<_> = Vec::new(); takes_vec_u8(x); }
fn main() {}
