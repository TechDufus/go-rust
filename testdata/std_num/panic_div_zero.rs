fn main() {
    let z = "0".parse::<i32>().unwrap();
    println!("{:?}", 5i32.checked_div(z));
    println!("{:?}", 5i32.checked_rem(z));
    println!("{}", 5i32.wrapping_div(1));
    println!("{}", 5i32.rem_euclid(z));
    println!("unreachable");
}
