// `opt.unwrap_or_else(Vec::new)` / `None.unwrap_or_else(String::new)`: a
// type's associated fn passed as the fallback (clap's derived getters).
fn get(n: u32) -> Option<std::vec::IntoIter<u32>> {
    if n > 0 { Some((0..n).collect::<Vec<_>>().into_iter()) } else { None }
}

fn main() {
    let a: Vec<u32> = get(3).map(|v| v.collect::<Vec<_>>()).unwrap_or_else(Vec::new);
    let b: Vec<u32> = get(0).map(|v| v.collect::<Vec<_>>()).unwrap_or_else(Vec::new);
    let c: String = None.unwrap_or_else(String::new);
    println!("{:?} {:?} {:?}", a, b, c);
}
