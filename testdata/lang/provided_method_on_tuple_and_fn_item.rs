// Provided trait methods on a tuple (`(one, one).void()` through the impl for
// `(P1, P2)`) and on a generic fn item (`empty.value(true)`, whose argument is
// not the fn's own; winnow's dec_int).
use std::marker::PhantomData;

#[derive(Debug)]
struct Ctx;

trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
    fn void(self) -> Void<Self, I, O, E>
    where
        Self: Sized,
    {
        Void { p: self, m: PhantomData }
    }
    fn value<O2: Clone>(self, v: O2) -> Value<Self, I, O, O2, E>
    where
        Self: Sized,
    {
        Value { p: self, v, m: PhantomData }
    }
}

struct Void<P, I, O, E> {
    p: P,
    m: PhantomData<(I, O, E)>,
}

impl<I, O, E, P: Parser<I, O, E>> Parser<I, (), E> for Void<P, I, O, E> {
    fn parse_next(&mut self, i: &mut I) -> Result<(), E> {
        self.p.parse_next(i).map(|_| ())
    }
}

struct Value<P, I, O, O2, E> {
    p: P,
    v: O2,
    m: PhantomData<(I, O, E)>,
}

impl<I, O, O2: Clone, E, P: Parser<I, O, E>> Parser<I, O2, E> for Value<P, I, O, O2, E> {
    fn parse_next(&mut self, i: &mut I) -> Result<O2, E> {
        self.p.parse_next(i).map(|_| self.v.clone())
    }
}

impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F {
    fn parse_next(&mut self, i: &mut I) -> Result<O, E> {
        self(i)
    }
}

impl<I, O1, O2, E, P1: Parser<I, O1, E>, P2: Parser<I, O2, E>> Parser<I, (O1, O2), E> for (P1, P2) {
    fn parse_next(&mut self, i: &mut I) -> Result<(O1, O2), E> {
        Ok((self.0.parse_next(i)?, self.1.parse_next(i)?))
    }
}

fn empty<I, E>(_: &mut I) -> Result<(), E> {
    Ok(())
}

fn one(i: &mut &str) -> Result<char, Ctx> {
    let c = i.chars().next().ok_or(Ctx)?;
    *i = &i[c.len_utf8()..];
    Ok(c)
}

fn main() {
    let mut s = "abc";
    println!("{:?} {:?}", (one, one).void().parse_next(&mut s), s);
    let r: Result<bool, Ctx> = empty.value(true).parse_next(&mut s);
    println!("{:?} {:?}", r, s);
    println!("{:?}", (one, one).void().parse_next(&mut s));
}
