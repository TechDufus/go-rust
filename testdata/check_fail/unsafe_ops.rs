//~ E0133
unsafe fn danger() -> i32 {
    1
}
static mut COUNT: u32 = 0;
extern "C" {
    fn abs(x: i32) -> i32;
}

unsafe fn inside() -> i32 {
    danger() + *(&COUNT as *const u32) as i32 // fine: unsafe fn body
}

fn main() {
    let x = 5;
    let p = &x as *const i32;
    let _ = danger(); // E0133: call to unsafe function
    let _ = *p; // E0133: dereference of raw pointer
    COUNT += 1; // E0133: use of mutable static
    let _ = abs(-3); // E0133: extern fns are unsafe
    let _ = &raw const COUNT; // fine: raw borrow of a static mut
    let _ = &raw const *p; // fine: no read through the pointer
    unsafe {
        let _ = danger() + *p + abs(-1) + inside();
        COUNT += 1;
        let f = || danger(); // fine: closures inherit the unsafe block
        let _ = f();
    }
}
