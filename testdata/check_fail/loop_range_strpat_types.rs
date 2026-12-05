//~ E0308
// Loop bodies must be (), range ends share one type, and a string literal
// pattern is `&str` (no further references are peeled).
fn returns_i32() -> i32 { 1 }
fn main() {
    let _ = 0u32..10i32;
    let s: &&str = &"x";
    match s { "abc" => {} _ => {} }
    loop {
        returns_i32()
    }
    while false {
        returns_i32()
    }
    for _ in 0..3 {
        1u8
    }
    // fine: unit or diverging tails, block-like tails, matching ranges and
    // string patterns on &str (also through match ergonomics)
    let t: &str = "y";
    match t { "abc" => {} _ => {} }
    match Some("z") { Some("abc") => {} _ => {} }
    let _ = 0u32..10;
    for i in 0..3 {
        if i == 1 { continue }
    }
    while false {
        ()
    }
}
