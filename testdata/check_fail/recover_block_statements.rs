// Syntax error recovery: a block-like statement (`if`, `match`, loops,
// blocks) with a syntax error is skipped up to its closing brace, so the
// statements after it are still parsed and checked, as in rustc.
fn a(x: bool, y: bool) {
    if x and y {
        println!("both");
    }
    let _: () = 0;
}
fn b(x: bool, y: bool) {
    while x or y {
        break;
    }
    let _: u8 = 3u16;
}
fn c(v: u8) {
    match v {
        0 >= {}
        _ => {}
    }
    let _: i32 = ();
}
// fine: an `else` after the brace belongs to the skipped statement
fn d(x: bool, y: bool) {
    if x and y {
    } else {
    }
    let _z: u8 = 1;
}
fn main() {}
