fn main() {
    println!("{}", 3u8.pow(5));
    println!("{}", 2i32.pow(30));
    println!("{}", 10u64.pow(19));
    let n = "1".parse::<u32>().unwrap();
    println!("{}", 2i32.pow(30 + n));
    println!("unreachable");
}
