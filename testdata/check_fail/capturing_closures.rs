//~ E0308
// Closures that mention locals do not coerce to fn pointers.
fn add(a: i32, b: i32) -> i32 {
    a + b
}
fn no_args(a: i32) -> fn() -> i32 {
    || a // E0308: captures a
}
fn plain() -> fn(i32) -> i32 {
    |x| x + 1 // fine: captures nothing
}
fn call(f: fn(u8) -> u8) -> u8 {
    f(1)
}
fn main() {
    let mut a = 0u8;
    let foo: fn(u8) -> u8 = |v: u8| { a += v; a }; // E0308
    let b = 1u8;
    let bar: fn() -> u8 = || { b }; // E0308
    let ok: fn(u8) -> u8 = |v| v * 2; // fine
    let n = call(|v| v + b); // E0308
    let m = call(|v| v + 1); // fine
    let cap = 3;
    let _ = match "+" {
        "+" => add,
        _ => |x: i32, y: i32| x - y + cap, // E0308
    };
    let precise = 5;
    let _f: fn() = || { let _ = precise; }; // E0308: a mention is enough
    let g = || b;
    let h = g;
    println!("{} {} {} {} {} {}", foo(1), bar(), ok(1), n, m, h());
    println!("{}", no_args(1)() + plain()(1));
}
