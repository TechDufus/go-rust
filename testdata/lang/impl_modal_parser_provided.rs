// A Self: Sized provided method of a supertrait (`Parser::parse`) called on
// `impl ModalParser<I, O, E>` (winnow / toml_edit), the closure impl taking
// I from its `F: FnMut(&mut I) -> ..` bound input.
#[derive(Debug)]
pub struct ErrMode<E>(E);

pub trait Parser<I, O, E> {
    fn parse(&mut self, mut input: I) -> Result<O, String>
    where
        Self: Sized,
        E: std::fmt::Debug,
    {
        self.parse_next(&mut input).map_err(|e| format!("{:?}", e))
    }
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
}

pub trait ModalParser<I, O, E>: Parser<I, O, ErrMode<E>> {}
impl<I, O, E, P> ModalParser<I, O, E> for P where P: Parser<I, O, ErrMode<E>> {}

impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E> {
        self(input)
    }
}

fn digits<'s>(count: &'s std::cell::Cell<u32>) -> impl ModalParser<&'static str, u32, &'static str> + 's {
    move |i: &mut &'static str| {
        let n: String = i.chars().take_while(|c| c.is_ascii_digit()).collect();
        *i = &i[n.len()..];
        count.set(count.get() + 1);
        n.parse::<u32>().map_err(|_| ErrMode("no digits"))
    }
}

fn main() {
    let c = std::cell::Cell::new(0);
    println!("{:?}", digits(&c).parse("123abc"));
    println!("{:?}", digits(&c).parse("x"));
    println!("{}", c.get());
}
