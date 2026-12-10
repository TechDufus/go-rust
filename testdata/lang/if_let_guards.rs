//@ edition: 2024
// Match guards with `if let` and let chains: each operand in order, a failed
// pattern or test falls through to the next arm, bindings reach the body.
enum Foo {
    Bar,
    Baz,
    Qux(u8),
}

fn qux(x: u8) -> Foo {
    Foo::Qux(x.rotate_left(1))
}

fn classify(v: Option<i32>, flag: bool) -> String {
    match v {
        Some(x) if let Some(y) = x.checked_mul(2) && y > 10 => format!("big {}", y),
        Some(x) if let 0 = x % 2 => format!("even {}", x),
        Some(x) if flag && let Ok(n) = u8::try_from(x) => format!("u8 {}", n),
        Some(_) => "other".to_string(),
        None if let true = flag => "none!".to_string(),
        None => "none".to_string(),
    }
}

fn main() {
    for (v, f) in [(Some(7), false), (Some(4), false), (Some(3), true), (Some(-3), true), (Some(1), false), (None, true), (None, false)] {
        println!("{}", classify(v, f));
    }
    match Some(42) {
        Some(x) if let Foo::Qux(y) = qux(x) => println!("qux {}", y),
        _ => panic!(),
    }
    match () {
        () | () if let x = 42 => println!("{}", x),
        _ => panic!(),
    }
    let s = String::from("hi");
    match s.len() {
        n if let Some(c) = s.chars().nth(n - 1) => println!("last {}", c),
        _ => {}
    }
    let _ = (Foo::Bar, Foo::Baz);
}
