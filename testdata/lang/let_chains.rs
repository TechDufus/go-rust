//@ edition: 2024
// Let chains (`if a && let P = x && c`, `while let .. && let ..`): each `let`
// binds for the conditions after it and the body; every failure takes the
// shared else branch.
#[derive(Debug)]
enum Tok {
    Num(i32),
    Word(&'static str),
}

fn classify(t: &Tok, strict: bool) -> &'static str {
    if strict && let Tok::Num(n) = t && *n > 10 {
        "big"
    } else if let Tok::Word(w) = t && w.len() > 3 {
        "long word"
    } else {
        "other"
    }
}

fn main() {
    let toks = [Tok::Num(5), Tok::Num(50), Tok::Word("hi"), Tok::Word("hello")];
    for t in &toks {
        println!("{:?} {} {}", t, classify(t, true), classify(t, false));
    }
    let mut it = toks.iter().peekable();
    let mut n = 0;
    while let Some(t) = it.next() && let Tok::Num(v) = t {
        n += v;
    }
    println!("{} {:?}", n, it.next());
    let opt = Some(3i32);
    let x = if let Some(a) = opt && let Some(b) = a.checked_mul(4) { b } else { 0 };
    println!("{}", x);
}
