// A provided trait method reached through `impl<I: Stream, C> PErr<I> for
// Ctx<C>` (winnow's default `ParserError::append`): the trait's I, left open by
// the impl, comes from the call's arguments.
trait Stream {
    type Checkpoint;
    fn checkpoint(&self) -> Self::Checkpoint;
    fn len_(&self) -> usize;
}

impl Stream for &'static str {
    type Checkpoint = usize;
    fn checkpoint(&self) -> usize {
        self.len()
    }
    fn len_(&self) -> usize {
        self.len()
    }
}

trait PErr<I: Stream>: Sized {
    fn from_input(input: &I) -> Self;
    fn append(self, _input: &I, _start: &<I as Stream>::Checkpoint) -> Self {
        self
    }
}

#[derive(Debug)]
struct Ctx<C>(Vec<usize>, Option<C>);

impl<I: Stream, C> PErr<I> for Ctx<C>
where
    I::Checkpoint: Copy + Into<usize>,
{
    fn from_input(input: &I) -> Self {
        Ctx(vec![input.len_()], None)
    }
}

trait Parser<I, E> {
    fn parse_next(&mut self, i: &mut I) -> Result<(), E>;
}

impl<I, E, F: FnMut(&mut I) -> Result<(), E>> Parser<I, E> for F {
    fn parse_next(&mut self, i: &mut I) -> Result<(), E> {
        self(i)
    }
}

fn run<I: Stream, E: PErr<I>, P: Parser<I, E>>(p: &mut P, input: &mut I) -> Result<(), E>
where
    I::Checkpoint: Copy,
{
    let start = input.checkpoint();
    match p.parse_next(input) {
        Err(e) => {
            return Err(e.append(input, &start));
        }
        Ok(o) => Ok(o),
    }
}

fn fail(_: &mut &'static str) -> Result<(), Ctx<u8>> {
    Err(Ctx(vec![1], None))
}

fn main() {
    let mut s = "abc";
    println!("{:?}", run(&mut fail, &mut s));
}
