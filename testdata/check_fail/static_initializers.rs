//~ E0080
use std::i8;
extern "C" {
    static symbol: u32;
}
static CRASH: u32 = unsafe { symbol };
pub static mut A: u32 = 0;
pub static mut B: () = unsafe { A = 1; };
static mut FOO: (u8, u8) = (42, 43);
static mut BAR: () = unsafe { FOO.0 = 99; };
pub static mut C: u32 = unsafe { C = 1; 0 };
pub static D: u32 = D;
const fn f<T>(x: T) {
    f(x);
}
const X: () = f(1);
const NEG_128: i8 = -128;
const NEG_NEG_128: i8 = -NEG_128;
// fine: a static may read a const or another (non-mut) static
static OK1: u32 = CRASH_FREE + 1;
static CRASH_FREE: u32 = 3;
const LOCAL: u32 = { let mut x = 1; x += 1; x };
// fine: borrowing a static (also itself) and writing locals or through a
// borrow taken at run time
struct Node { next: Option<&'static Node> }
static SELF_REF: Node = Node { next: Some(&SELF_REF) };
static ADDR: &u32 = &CRASH_FREE;
fn main() {
    let _ = (OK1, LOCAL, ADDR, SELF_REF.next.is_some());
    unsafe { A = 2; }
}
