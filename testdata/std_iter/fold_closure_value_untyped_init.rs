// `fold(None, &add)` / `fold(None, add)`: the callable's result types the
// untyped init.
fn main() {
    let add = |acc: Option<u64>, b: u64| Some(acc.unwrap_or(0) + b);
    println!("{:?}", vec![3u64, 4, 5].into_iter().fold(None, &add));
    println!("{:?}", vec![3u64, 4, 5].into_iter().fold(None, add));
    let s = |acc: u64, b: u64| acc + b;
    println!("{:?}", vec![3u64, 4, 5].into_iter().fold(0, s));
}
