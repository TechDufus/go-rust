// unused_unsafe: blocks with no unsafe operation of their own, and blocks
// nested in a used one (with an operation, or where the lint is allowed).
#![deny(unused_unsafe)]
#![allow(dead_code)]
static mut S: u32 = 0;
unsafe fn uf() {}
union U { a: u32 }
fn a() { unsafe {} }
fn b() { unsafe { let _x = 1 + 2; } }
fn c() { unsafe { unsafe { uf(); } } }
fn d() { unsafe { uf(); unsafe { uf(); } } }
unsafe fn e() { unsafe { uf(); } }
unsafe fn f() { unsafe {} }
unsafe fn g() { unsafe { let _ = 1; } uf(); }
fn h() { unsafe { let _c = || unsafe { uf(); }; } }
fn i() { let _c = || unsafe { uf(); }; }
// fine
fn k() { unsafe { uf(); } }
fn l(p: *const u8) { let _ = unsafe { *p }; }
fn m() { let _ = unsafe { S }; }
fn n(u: U) { let _ = unsafe { u.a }; }
fn o() { let mut v: Vec<u8> = Vec::new(); unsafe { v.set_len(0); } }
fn q() { let _: u32 = unsafe { std::mem::transmute(1i32) }; }
fn r(x: &[u8]) { let _ = unsafe { x.get_unchecked(0) }; }
fn s() {
    #[allow(unused_unsafe)]
    unsafe {
        {
            unsafe { uf() }
        }
    }
}
fn t() { let mut v: Vec<u8> = Vec::new(); unsafe { v.set_len(0); let _c = || unsafe { v.set_len(0) }; } }
fn w() { unsafe { k(); } }
fn main() {}
