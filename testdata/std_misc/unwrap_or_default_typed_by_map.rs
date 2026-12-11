// `None.map(f).unwrap_or_default()` with no expected type: T comes from f's
// result (`to_string()` is a String), which the runtime None does not carry.
fn main() {
    let o = None::<String>;
    let s = o.map(|s| s.as_str().to_string()).unwrap_or_default();
    println!("[{}] {}", s, s.len());
    let n = Some(4u8).map(|x| x as u32 * 2).unwrap_or_default();
    println!("{}", n + 1);
    let e = None::<&str>.map(|x| x.len()).unwrap_or_default();
    println!("{}", e);
}
