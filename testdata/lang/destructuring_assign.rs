// Destructuring assignment into tuples, arrays, structs and tuple structs
// (with `_`, `..` and `(..)`, nested, non-Copy values), `let (a, b);`
// declarations, nested or-patterns that bind (each alternative is tried
// with the guard in order) and macros in pattern position.
#[derive(Debug)]
struct P {
    x: i32,
    y: String,
}

#[derive(Debug)]
struct T(i32, i32, i32);

macro_rules! id {
    ($p:pat) => {
        $p
    };
}

fn main() {
    let (mut a, mut b);
    (a, b) = (1, 2);
    (b, a) = (a, b);
    println!("{} {}", a, b);
    (a, .., b) = (7, 8, 9);
    println!("{} {}", a, b);
    (.., a) = (3, 4);
    (..) = (5, 6);
    (_, b) = (0, 10);
    println!("{} {}", a, b);
    ((a, b), (..)) = ((11, 12), ());
    println!("{} {}", a, b);

    let (mut s, mut t) = (String::from("s"), String::from("t"));
    (t, s) = (s, t);
    println!("{} {}", s, t);

    let (c, d);
    [c, .., d] = [1, 2, 3, 4];
    println!("{} {}", c, d);

    let (x, y);
    P { x, y } = P { x: 5, y: "why".to_string() };
    println!("{} {}", x, y);
    let (m, n);
    T(m, _, n) = T(1, 2, 3);
    println!("{} {}", m, n);

    match Some((3, 42)) {
        Some((v, _) | (_, v)) if v > 10 => println!("guard picked {}", v),
        _ => unreachable!(),
    }
    match (Some(1), Some(2)) {
        (id!(Some(v)), _) | (_, id!(Some(v))) => println!("macro {}", v),
        _ => {}
    }
    if let (id!(None), w) | (Some(w), _) = (Some(5), 6) {
        println!("if-let {}", w);
    }
}
