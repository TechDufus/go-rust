//~ noncode:8
#![deny(unreachable_patterns)]
// Match arms and alternatives no value can reach, by pattern usefulness.
enum Foo { A(u8, u8), B }
struct S { a: u8, b: bool }
fn main() {
    let v: &[(u8, u8)] = &[];
    match v {
        [(1, 2), (2, 3), b] => {}
        [_, _, _] => {}
        [(1, 2), (2, 3), b] => {}
        _ => {}
    }
    let s: &[u8] = &[];
    match s {
        [84, 69, 83, 84] => {}
        [_, _, _, _] => {}
        [84, 69, 83, 84] => {}
        _ => {}
    }
    match s {
        [t, ..] if *t > 1 => {}
        [_, ..] => {}
        [1, ..] => {}
        [] => {}
    }
    match Foo::A(1, 2) {
        Foo::A(_, _) => {}
        Foo::A(_, 1) => {}
        Foo::B => {}
    }
    match (S { a: 1, b: true }) {
        S { .. } => {}
        S { a: 1, .. } => {}
    }
    match 5u8 {
        0..=10 => {}
        5 | 11 => {}
        12..=255 => {}
    }
    match (true, 1u8) {
        (true, _) | (false, 0) => {}
        (false, _) => {}
        (true, 3) => {}
    }
    // fine: guarded arms, overlapping but useful ranges, slices of new lengths
    match 7u8 {
        x if x > 3 => {}
        0..=5 => {}
        6..=9 => {}
        _ => {}
    }
    match s {
        [_, _] => {}
        [_, ..] => {}
        [] => {}
    }
    let a = [1u8, 2];
    match a {
        [1, _] => {}
        [_, _] => {}
        [1, 2] => {}
    }
    // fine: under a guard each alternative is tried in turn
    match (3, 42) {
        (a, _) | (_, a) if a > 10 => {}
        _ => {}
    }
}
