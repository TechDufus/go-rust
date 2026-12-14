// An impl parameter that appears as a trait argument with a default
// (`trait AddCtx<I, C = &'static str>`) is fixed by the impl's bound on a
// known parameter first (winnow's `impl<I, C, E: AddContext<I, C>>
// AddContext<I, C> for ErrMode<E>` with E = ContextError<StrContext>), not
// by the trait's default.
#[derive(Debug)]
struct Ctx<C>(Vec<C>);

#[derive(Debug)]
enum Mode<E> {
    Back(E),
}

trait AddCtx<I, C = &'static str> {
    fn add(self, input: &I, c: C) -> Self;
}

impl<I, C> AddCtx<I, C> for Ctx<C> {
    fn add(mut self, _input: &I, c: C) -> Self {
        self.0.push(c);
        self
    }
}

impl<I, C, E: AddCtx<I, C>> AddCtx<I, C> for Mode<E> {
    fn add(self, input: &I, c: C) -> Self {
        match self {
            Mode::Back(e) => Mode::Back(e.add(input, c)),
        }
    }
}

#[derive(Debug, Clone)]
enum Label {
    Expected(char),
}

fn with_ctx<I, C: Clone, E: AddCtx<I, C>>(r: Result<u8, E>, i: &I, c: C) -> Result<u8, E> {
    r.map_err(|err| err.add(i, c.clone()))
}

fn main() {
    let r: Result<u8, Mode<Ctx<Label>>> = Err(Mode::Back(Ctx(vec![])));
    let r = with_ctx(r, &"x", Label::Expected('.'));
    let r = with_ctx(r, &"x", Label::Expected(']'));
    println!("{:?}", r);
    let ok: Result<u8, Mode<Ctx<Label>>> = Ok(7);
    println!("{:?}", with_ctx(ok, &"y", Label::Expected('#')));
    let s: Result<u8, Mode<Ctx<&str>>> = Err(Mode::Back(Ctx(vec![])));
    println!("{:?}", with_ctx(s, &1u8, "lit"));
}
