fn main() {
    println!("{}", (i32::MIN + 1).abs());
    let m = i32::MIN;
    println!("{}", m.wrapping_abs());
    println!("{}", m.abs());
    println!("unreachable");
}
