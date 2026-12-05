//~ E0133
#![deny(unsafe_op_in_unsafe_fn)]
unsafe fn danger() {}
static mut N: u32 = 0;
unsafe fn f(p: *const u8) -> u8 {
    danger();
    N += 1;
    unsafe { danger(); }
    *p
}
fn main() {}
