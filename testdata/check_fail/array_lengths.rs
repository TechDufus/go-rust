//~ E0308
const SIZE: u32 = 4;
const OK: usize = 2;
struct Data([u8; 5_i32]);
struct Fine<const N: usize>([u8; N]);
fn main() {
    let _x: [u8; SIZE] = [0; 4];
    let _y = [0u8; OK];
    let _z = [(); 3];
    let _w = [9; true];
    let _v: [u8; { OK + 1 }] = [0; 3];
    let _u = [0u8; 2i64];
}
