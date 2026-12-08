// Std trait methods called by path (`Iterator::cmp(a, b)`, `Ord::max(x, y)`),
// comparison methods on builtin types, is_multiple_of, and trim_start /
// trim_end with their deprecated trim_left / trim_right aliases.
use std::cmp::Ordering;

fn main() {
    let a = [1, 2, 3];
    let b = [1, 2, 4];
    println!("{:?}", Iterator::cmp(a.iter(), b.iter()));
    println!("{:?}", Iterator::eq(a.iter(), a.iter()));
    println!("{:?}", Ord::cmp(&3, &1));
    println!("{:?}", Ord::max(4, 9));
    println!("{:?}", PartialOrd::partial_cmp(&1.5, &0.5));
    println!("{:?}", Iterator::max(a.iter()));
    let o: Ordering = Ord::cmp("a", "b");
    println!("{:?}", o);
    println!("{} {}", 12u32.is_multiple_of(4), 7usize.is_multiple_of(0));
    println!("[{}] [{}] [{}]", "  x  ".trim_start(), "  x  ".trim_end(), "\ty\n".trim_right());
}
