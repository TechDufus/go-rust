// A generic fn item used as a value (`(p, eof).parse_next(&mut input)`, as
// winnow's `Parser::parse` does) takes its type arguments from where it is
// used: the tuple impl's bounds select the blanket `impl Parser for F` and
// its `FnMut(&mut I)` bound fixes `eof`'s parameter.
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

fn eof<I: Len>(input: &mut I) -> Result<usize, ()> {
    if input.len() == 0 { Ok(7) } else { Err(()) }
}

trait Len {
    fn len(&self) -> usize;
}
impl<'a> Len for &'a str {
    fn len(&self) -> usize { str::len(self) }
}

fn whole<P: Parser<&'static str, i64>>(mut p: P, s: &'static str) -> Result<(i64, usize), ()> {
    let mut input = s;
    (p, eof).parse_next(&mut input)
}

fn main() {
    println!("{:?}", whole(digit, "5"));
    println!("{:?}", whole(digit, "56"));
}
