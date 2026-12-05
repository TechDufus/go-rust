fn main() {
    println!("{}", 16i32.isqrt());
    let n = -("1".parse::<i32>().unwrap());
    println!("{:?}", n.checked_isqrt());
    println!("{}", n.isqrt());
    println!("unreachable");
}
