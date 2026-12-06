// Format arguments no placeholder, width or precision refers to are an
// error (no code), reported once per macro at the first unused one.
fn main() {
    println!("Hello", "World");
    println!("{}", 1, 2);
    println!("{}", 1, x = 2);
    let _ = format!("a", 1, 2);
    println!("{0}", 1, 2);
    // fine
    println!("{} {}", 1, 2);
    println!("{x}", x = 2);
    println!("{0} {0}", 1);
    println!("{:.*}", 2, 1.5);
    println!("{:1$}", 7, 5);
    let w = 3;
    println!("{:w$}", 1);
    println!("{:>width$}", 1, width = 4);
}
