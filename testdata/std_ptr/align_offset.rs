// Raw-pointer alignment queries: align_offset in units of the pointee
// (usize::MAX when impossible), is_aligned against align_of::<T>(); also
// inside a debug_assert_eq!, which release builds compile but skip.
#[repr(align(8))]
#[derive(Clone, Copy)]
struct G(u64);

fn main() {
    let words = [0u64; 4];
    let bytes = words.as_ptr() as *const u8;
    for i in 0..9 {
        let p = bytes.wrapping_add(i);
        print!("{} ", p.align_offset(8));
    }
    println!();
    let w16 = bytes.wrapping_add(1) as *const u16;
    println!("{}", w16.align_offset(2) == usize::MAX);
    let g = [G(1), G(2)];
    let gp = g.as_ptr();
    println!("{} {}", gp.is_aligned(), (gp as *const u8).wrapping_add(4).cast::<G>().is_aligned());

    debug_assert_eq!(gp.align_offset(std::mem::align_of::<G>()), 0);
    println!("{}", g[1].0);
}
