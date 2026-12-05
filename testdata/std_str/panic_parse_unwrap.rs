fn main() {
    let good: i32 = "12".parse().unwrap();
    println!("{}", good);
    let bad: u8 = "256".parse().unwrap();
    println!("unreachable {}", bad);
}
