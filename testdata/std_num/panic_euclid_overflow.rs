fn main() {
    let m = i32::MIN;
    let d = -("1".parse::<i32>().unwrap());
    println!("{:?}", m.checked_div_euclid(d));
    println!("{}", m.wrapping_div_euclid(d));
    println!("{}", m.div_euclid(d));
    println!("unreachable");
}
