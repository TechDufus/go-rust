// Syntax corner cases rustc accepts.
#[derive(Debug)]
struct Foo {
    x: i32,
}

struct Split<T: Clone +=  ()> {
    t: T,
}

type Unary = fn(i32) -> i32;

fn classify(t: ((i32, i32), i32)) -> &'static str {
    match t {
        // A struct literal in an `if let` guard.
        _ if let Foo { x: 0.. } = Foo { x: t.0. 1 } => "nonnegative",
        _ => "negative",
    }
}

fn range() -> std::ops::RangeToInclusive<i32> {
    return ..=3;
}

fn main() {
    let tuple = ((1, -2), 3);
    // Whitespace after a float-looking tuple index.
    println!("{}", tuple.0. 0);
    println!("{}", classify(tuple));
    println!("{}", classify(((0, 5), 1)));
    let s: Split = Split { t: () };
    let () = s.t;
    let f: Unary = |x| x * 2;
    println!("{} {:?}", f(21), range());
}
