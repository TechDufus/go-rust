// size_hint of integer ranges is exact: (len, Some(len)), shrinking as items
// are taken, (0, Some(0)) once exhausted; also for a full-width u8 range.
fn main() {
    let mut long = 0..=255u8;
    let mut short = 42..=42u8;
    println!("{:?} {:?}", long.size_hint(), short.size_hint());
    long.next();
    short.next();
    println!("{:?} {:?} {}", long.size_hint(), short.size_hint(), short.is_empty());
    let mut r = 3..7i32;
    r.next_back();
    println!("{:?} {}", r.size_hint(), r.len());
    let empty = 5..2u32;
    println!("{:?}", empty.size_hint());
}
