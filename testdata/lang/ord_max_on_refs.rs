// `Ord::max` / `cmp::max` over `&u64` (rayon's `reduce_with(Ord::max)`):
// Self is the reference, so the result is one of the references.
use std::cmp;

fn reduce_with<T, F: Fn(T, T) -> T>(v: Vec<T>, f: F) -> Option<T> {
    let mut it = v.into_iter();
    let first = it.next()?;
    Some(it.fold(first, |a, b| f(a, b)))
}

fn main() {
    let a = [3u64, 9, 4];
    let refs: Vec<&u64> = a.iter().collect();
    println!("{:?}", reduce_with(refs.clone(), Ord::max));
    println!("{:?}", reduce_with(refs.clone(), cmp::max));
    println!("{:?}", reduce_with(refs, Ord::min));
    let x = &a[0];
    let y = &a[1];
    let m: &u64 = x.max(y);
    println!("{} {}", m, cmp::min(x, y));
}
