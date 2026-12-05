//~ E0308 E0061 E0063 E0560 E0609 E0277 E0369 E0600
struct S {
    a: i32,
    b: String,
}

#[derive(Debug)]
struct NoDisplay;

fn take(x: i32, y: &str) -> usize {
    y.len() + x as usize
}

fn wrong_ret() -> i32 {
    "seven" // E0308
}

fn main() {
    let x: u8 = "x"; // E0308
    take(1); // E0061
    let s = S { a: 1 }; // E0063
    let t = S { a: 1, b: String::new(), c: 3 }; // E0560
    println!("{}", t.missing); // E0609
    println!("{}", NoDisplay); // E0277
    let _ = true + false; // E0369
    let _ = -"neg"; // E0600
    if 1 {} // E0308
    let _ = (x, s, wrong_ret());
}
