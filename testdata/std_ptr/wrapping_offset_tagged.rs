// once_cell's tagged queue pointer: wrapping_offset / wrapping_add leave
// the allocation without UB, so an address-1 tag masked back to 0 is null.
fn addr<T>(p: *mut T) -> usize {
    p as usize
}

fn with_addr<T>(p: *mut T, a: usize) -> *mut T {
    let off = (a as isize).wrapping_sub(addr(p) as isize);
    (p as *mut u8).wrapping_offset(off) as *mut T
}

struct Node {
    v: u32,
    next: *mut Node,
}

fn main() {
    // A tagged empty list: address 1 (state bit), no node.
    let tagged = 1usize as *mut Node;
    let mut cur = with_addr(tagged, addr(tagged) & !3);
    let mut n = 0;
    while !cur.is_null() {
        n += 1;
        cur = unsafe { (*cur).next };
    }
    println!("{} {}", n, cur.is_null());
    let mut b = Node { v: 9, next: std::ptr::null_mut() };
    let p: *mut Node = &mut b;
    println!("{} {}", b.v, (p as *mut u8).wrapping_add(4).wrapping_sub(4) == p as *mut u8);
}
