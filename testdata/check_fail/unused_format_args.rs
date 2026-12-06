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

// Other macros of the format family, and format strings that are not a
// plain literal.
fn more() {
    use std::fmt::Write;
    println!(concat!("{}", " {}"), 1, 2);
    println!(r"{}", 1);
    println!("{{}} {}", 1);
    let mut s = String::new();
    write!(s, "{} {}", 1, 2).unwrap();
    assert!(true, "{}", 1);
    assert_eq!(1, 1, "{x}", x = 2);
    let _ = format_args!("{:.*}", 1, 2.0);
    if false { panic!("{}", 1) }
    if false { unreachable!("{:?}", 1) }
    eprint!("{0:1$}", 1, 3);
    // errors
    println!(concat!("{}"), 1, 2);
    write!(s, "{}", 1, 2).unwrap();
}
