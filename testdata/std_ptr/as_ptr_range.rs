// as_ptr_range / as_mut_ptr_range on arrays, slices and Vec: start and
// one-past-the-end pointers (comparable, offset_from, writable through).
fn main() {
    let v = [1u32, 2, 3, 4];
    let r = v.as_ptr_range();
    println!("{} {}", unsafe { r.end.offset_from(r.start) }, unsafe { *r.start });
    let s = &v[1..3];
    let r2 = s.as_ptr_range();
    println!("{} {}", r2.start == r.start.wrapping_add(1), r2.end == r.end.wrapping_sub(1));
    println!("{}", r.contains(&s.as_ptr()));
    let lo = &v[0..2];
    let hi = &v[2..4];
    println!("{}", lo.as_ptr() >= hi.as_ptr_range().end);
    let mut m = vec![5u8, 6];
    let mr = m.as_mut_ptr_range();
    unsafe { *mr.end.sub(1) = 9 };
    println!("{:?}", m);
    let e: [u8; 0] = [];
    let er = e.as_ptr_range();
    println!("{}", er.start == er.end);
}
