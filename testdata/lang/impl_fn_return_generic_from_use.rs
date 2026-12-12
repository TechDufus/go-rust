// `fn not_full<T>(..) -> impl Fn(&T) -> bool` (rayon's find) gets T from the
// take_while it is passed to; an untyped `vec![..]` passed for
// `I: IntoIterator<Item = u64>` is a Vec<u64>.
use std::sync::atomic::{AtomicBool, Ordering};

fn not_full<T>(found: &AtomicBool) -> impl Fn(&T) -> bool + '_ {
    move |_| !found.load(Ordering::Relaxed)
}

fn first_even<I: IntoIterator<Item = u64>>(iter: I, found: &AtomicBool) -> Option<u64> {
    iter.into_iter().take_while(not_full(found)).find(|x| *x % 2 == 0)
}

fn main() {
    let found = AtomicBool::new(false);
    println!("{:?}", first_even(vec![3, 5, 6, 8], &found));
    println!("{:?}", first_even(vec![5, 6_000_000_000, 8], &found));
    found.store(true, Ordering::Relaxed);
    println!("{:?}", first_even(vec![3, 5, 6, 8], &found));
    let words = vec!["a".to_string(), "bb".to_string()];
    let f = AtomicBool::new(false);
    let n = words.iter().take_while(not_full(&f)).count();
    println!("{}", n);
}
