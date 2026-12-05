fn main() {
    println!("{}", 200u8.checked_next_power_of_two().is_none());
    println!("{}", 128u8.next_power_of_two());
    println!("{}", 129u8.next_power_of_two());
    println!("unreachable");
}
