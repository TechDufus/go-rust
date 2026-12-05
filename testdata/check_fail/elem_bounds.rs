// Vec/slice methods needing Ord or PartialEq of the element, iterator
// max/min needing Ord, and radix/exponent format specs on non-numbers.
#[derive(Debug, Clone)]
struct X;
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
struct Y;
fn main() {
    let mut b = vec![X, X];
    b.sort();
    b.sort_unstable();
    b.dedup();
    let _ = b.contains(&X);
    let _ = b.binary_search(&X);
    let _ = b.iter().max();
    let _ = format!("{:X}", "3");
    let _ = format!("{:x}", 1.5);
    // fine
    let mut c = vec![Y, Y];
    c.sort();
    c.dedup();
    let _ = c.contains(&Y);
    let _ = c.iter().max();
    let _ = format!("{:X}", 255);
    b.sort_by(|_, _| std::cmp::Ordering::Equal);
    let z = vec![Z];
    let _ = z.contains(&Z);
}
struct Z;
impl PartialEq for Z {
    fn eq(&self, _: &Z) -> bool {
        true
    }
}
