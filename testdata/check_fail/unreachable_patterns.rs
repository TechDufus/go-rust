//~ noncode:4
#![deny(unreachable_patterns)]
fn f(x: u8, o: Option<u8>, t: (u8, bool)) -> u8 {
    let a = match x {
        1 => 1,
        2 | 1 => 2,
        n if n > 9 => 3,
        _ => 4,
        3 => 5,
    };
    let b = match o {
        None => 0,
        None => 1,
        Some(v) => v,
    };
    let c = match t {
        (_, _) => 0,
        (1, true) => 1,
    };
    let d = match x {
        y => y,
        #[allow(unreachable_patterns)]
        _ => 0,
    };
    a + b + c + d
}
fn main() {
    let _ = f(1, None, (1, true));
}
