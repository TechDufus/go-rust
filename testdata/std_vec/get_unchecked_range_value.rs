// get_unchecked / get_unchecked_mut with a Range / RangeInclusive value
// (zerovec's get_things_range), not a range literal.
use std::ops::Range;

fn span(v: &[u8], i: usize) -> Range<usize> {
    i..v.len().min(i + 3)
}

fn main() {
    let v = [10u8, 20, 30, 40, 50];
    let r = span(&v, 1);
    let s = unsafe { v.get_unchecked(r.clone()) };
    println!("{:?} {:?}", s, r);
    let mut w = vec![1, 2, 3, 4];
    let r2 = 2..4;
    unsafe { w.get_unchecked_mut(r2)[0] = 9 };
    let ri = 0..=1;
    println!("{:?} {:?}", w, unsafe { w.get_unchecked(ri) });
}
