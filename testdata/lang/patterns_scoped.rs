// Patterns whose meaning depends on scope or on the field count: an
// imported unit variant (`use Color::cyan`) inside a tuple pattern is a
// refutable test, not a binding; `..` in a tuple-struct pattern skips the
// middle fields; or-patterns bind through `let`, `let .. else`, `while let`
// and function parameters.
#![allow(non_camel_case_types)]
use Color::{cyan, yellow};

#[derive(Clone, Copy)]
enum Color {
    cyan,
    yellow,
}

fn eq(a: Color, b: Color) -> bool {
    match (a, b) {
        (cyan, cyan) => true,
        (yellow, yellow) => true,
        _ => false,
    }
}

struct S(u8, u8, u8, u8, u8);

enum E {
    V(u8),
    U(u8),
    W,
}

fn or_param((Ok(y) | Err(y)): Result<u32, u32>) -> u32 {
    y
}

fn main() {
    println!("{} {}", eq(cyan, cyan), eq(cyan, yellow));

    let s = S(1, 2, 3, 4, 5);
    match s {
        S(a, .., b, c) => println!("{} {} {}", a, b, c),
    }
    if let S(a, b, .., c) = s {
        println!("{} {} {}", a, b, c);
    }
    match s {
        S(.., e) => println!("{}", e),
    }

    let r: Result<u32, u32> = Err(5);
    let (Ok(y) | Err(y)) = r;
    println!("{} {}", y, or_param(Ok(7)));

    let (E::V(x) | E::U(x)) = E::U(9) else {
        panic!();
    };
    println!("{}", x);

    let mut e = E::V(10);
    let mut n = 0;
    while let E::V(x) | E::U(x) = e {
        n += x;
        e = if n < 20 { E::U(1) } else { E::W };
    }
    println!("{}", n);
}
