use std::mem::offset_of;
fn main() {
    println!("{}", offset_of!((u8, u16), 1));
    println!("{}", offset_of!(((u8, u16), u8), 0));
    println!("{}", offset_of!(((u8, u16), u8), 0 . 1));
    println!("{}", offset_of!(((u8, u16), u8), 0.1));
}
