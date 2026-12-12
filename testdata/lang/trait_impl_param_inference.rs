// Generic params a call leaves open, inferred through trait impls (winnow's
// parser combinators): a tuple impl's element parsers fix its output
// (`impl<I, O1, O2, P1: Parser<I, O1>, P2: Parser<I, O2>> Parser<I, (O1, O2)>
// for (P1, P2)`), later arguments see what earlier ones fixed through a
// bound (`fold(init, op)`), an `impl Parser<&str, O>` argument fixes O from
// the one impl for its type, and an `-> impl Parser<..>` value implements
// the trait with its own arguments. A provided method's own generics (`map<G,
// O2>`) are not the impl's same-named params.
use std::marker::PhantomData;

trait Parser<I, O> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, ()>;
    fn map<G, O2>(self, g: G) -> Map<Self, G, O>
    where
        G: FnMut(O) -> O2,
        Self: Sized,
    {
        Map { p: self, g, _o: PhantomData }
    }
}

impl<I, O, F: FnMut(&mut I) -> Result<O, ()>> Parser<I, O> for F {
    fn parse_next(&mut self, input: &mut I) -> Result<O, ()> {
        self(input)
    }
}

impl<I, O1, O2, P1: Parser<I, O1>, P2: Parser<I, O2>> Parser<I, (O1, O2)> for (P1, P2) {
    fn parse_next(&mut self, input: &mut I) -> Result<(O1, O2), ()> {
        let a = self.0.parse_next(input)?;
        let b = self.1.parse_next(input)?;
        Ok((a, b))
    }
}

struct Map<P, G, O> {
    p: P,
    g: G,
    _o: PhantomData<O>,
}

impl<I, O, O2, P: Parser<I, O>, G: FnMut(O) -> O2> Parser<I, O2> for Map<P, G, O> {
    fn parse_next(&mut self, input: &mut I) -> Result<O2, ()> {
        let o = self.p.parse_next(input)?;
        Ok((self.g)(o))
    }
}

struct Repeat<P, I, O> {
    p: P,
    _m: PhantomData<(I, O)>,
}

fn repeat<I, O, P: Parser<I, O>>(p: P) -> Repeat<P, I, O> {
    Repeat { p, _m: PhantomData }
}

impl<I, O, P: Parser<I, O>> Repeat<P, I, O> {
    fn fold<R, Init: FnMut() -> R, Op: FnMut(R, O) -> R>(mut self, mut init: Init, mut op: Op) -> impl FnMut(&mut I) -> Result<R, ()> {
        move |input: &mut I| {
            let mut acc = init();
            while let Ok(o) = self.p.parse_next(input) {
                acc = op(acc, o);
            }
            Ok(acc)
        }
    }
}

fn digit(s: &mut &str) -> Result<i64, ()> {
    let c = s.chars().next().ok_or(())?;
    let d = c.to_digit(10).ok_or(())?;
    *s = &s[1..];
    Ok(d as i64)
}

fn sign(s: &mut &str) -> Result<char, ()> {
    match s.chars().next() {
        Some(c) if c == '+' || c == '-' => {
            *s = &s[1..];
            Ok(c)
        }
        _ => Err(()),
    }
}

impl<'a> Parser<&'a str, char> for char {
    fn parse_next(&mut self, input: &mut &'a str) -> Result<char, ()> {
        match input.chars().next() {
            Some(c) if c == *self => {
                *input = &input[c.len_utf8()..];
                Ok(c)
            }
            _ => Err(()),
        }
    }
}

fn ws<'a, O>(mut p: impl Parser<&'a str, O>) -> impl Parser<&'a str, O> {
    move |s: &mut &'a str| {
        *s = s.trim_start();
        let o = p.parse_next(s)?;
        *s = s.trim_start();
        Ok(o)
    }
}

fn pm<'a>(s: &mut &'a str) -> Result<char, ()> {
    match '+'.parse_next(s) {
        Ok(c) => Ok(c),
        Err(()) => '-'.parse_next(s),
    }
}

fn expr(s: &mut &str) -> Result<i64, ()> {
    let init = digit.parse_next(s)?;
    repeat((ws(pm), digit))
        .fold(move || init, |acc, (op, r)| {
            if op == '+' { acc + r } else { acc - r }
        })
        .parse_next(s)
}

fn main() {
    let mut p = repeat((sign, digit)).fold(|| 0i64, |acc, (op, r)| if op == '+' { acc + r } else { acc - r });
    let mut s0 = "+1+2-4+9";
    println!("{:?}", p(&mut s0));
    let mut q = (digit, sign).map(|(d, c)| format!("{}{}", d, c));
    let mut t0 = "7-";
    println!("{:?}", q.parse_next(&mut t0));
    let mut s = "1 + 2 - 4 +9";
    println!("{:?}", expr(&mut s));
    let mut t = "(x";
    println!("{:?} {:?}", ws('(').parse_next(&mut t), t);
}
