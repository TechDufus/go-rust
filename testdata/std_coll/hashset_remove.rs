// HashSet::remove (struct and String elements, by &str) keeps the probe table
// consistent for later contains / iteration.
use std::collections::HashSet;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, PartialOrd, Ord)]
struct Id(u32);

fn main() {
    let mut s: HashSet<Id> = (0..40).map(Id).collect();
    let mut removed = 0;
    for i in (0..40).step_by(3) {
        if s.remove(&Id(i)) {
            removed += 1;
        }
    }
    println!("{} {} {} {}", removed, s.len(), s.remove(&Id(0)), s.contains(&Id(1)));
    let mut v: Vec<_> = s.iter().copied().collect();
    v.sort();
    println!("{:?}", &v[..5]);
    let mut w: HashSet<String> = ["a", "b"].iter().map(|x| x.to_string()).collect();
    w.remove("a");
    println!("{:?} {}", w.contains("a"), w.contains("b"));
}
