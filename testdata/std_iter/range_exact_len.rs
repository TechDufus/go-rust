// ExactSizeIterator::len of integer ranges: items left, 0 when empty or
// exhausted; signed ranges spanning the type's width do not overflow.
fn main() {
    let r = 3..10usize;
    println!("{} {}", r.len(), (0..0u32).len());
    let span: std::ops::Range<usize> = 4..9;
    println!("{} {:?} {}", span.len(), span, span.is_empty());
    println!("{} {} {}", (-5i32..3).len(), (i32::MIN..i32::MAX).len(), (250u8..=255).len());
    let mut r = 1..=3u16;
    r.next();
    println!("{}", r.len());
    r.next();
    r.next();
    println!("{} {} {}", r.len(), (5..=2i16).len(), (7..3i32).len());
    let mut it = 0..4u8;
    it.next_back();
    println!("{}", it.len());
}
