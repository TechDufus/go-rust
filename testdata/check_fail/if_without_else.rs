//~ E0317 E0308
fn stmt(c: bool) {
    if c {
        1u8
    };
}
fn tail_unit(c: bool) {
    if c {
        1u8
    }
}
fn let_untyped(c: bool) {
    let _x = if c { 1u8 };
}
fn let_typed(c: bool) {
    let _x: u8 = if c { 1u8 };
}
fn tail_typed(c: bool) -> u8 {
    if c { 1u8 }
}
fn block_stmt(c: bool) {
    if c {
        let _a = 1;
        String::new()
    }
    println!();
}
// fine: unit blocks, diverging blocks, `if` in unit positions
fn fine(c: bool, v: &mut Vec<u8>) {
    if c {
        v.push(1);
    }
    if c {
        return;
    }
    let _u = if c {};
    if c { () };
}
fn main() {}
