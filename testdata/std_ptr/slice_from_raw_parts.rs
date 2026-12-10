// ptr::slice_from_raw_parts(_mut): raw slice pointers from a thin pointer and
// a length, written through and read back (len on the raw pointer).
use core::ptr;

fn main() {
    let mut v = vec![10u32, 20, 30, 40];
    let raw: *mut [u32] = ptr::slice_from_raw_parts_mut(v.as_mut_ptr().wrapping_add(1), 2);
    unsafe {
        (*raw)[0] += 5;
        println!("{} {:?}", raw.len(), &*raw);
    }
    let c: *const [u32] = ptr::slice_from_raw_parts(v.as_ptr(), 3);
    println!("{:?} {}", unsafe { &*c }, c.len());
    println!("{:?}", v);
}
