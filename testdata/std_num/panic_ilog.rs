fn main() {
    println!("{}", 1u32.ilog2());
    let z = "0".parse::<u32>().unwrap();
    println!("{}", z.ilog10());
    println!("unreachable");
}
