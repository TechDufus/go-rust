// A struct literal through a bare generic alias (`By { .. }` with
// `type By<I, P> = Co<I, Wrap<P>, NoCount>`, itertools DedupBy) takes the
// returned instance's arguments.
#[derive(Debug)]
struct Co<I, F, C> {
    iter: I,
    last: Option<u8>,
    f: F,
    c: C,
}

#[derive(Debug)]
struct Wrap<DP>(DP);

#[derive(Debug)]
struct NoCount;

#[derive(Debug)]
struct Eq1;

type By<I, P> = Co<I, Wrap<P>, NoCount>;

fn by<I, P>(iter: I, p: P) -> By<I, P> {
    By { last: None, iter, f: Wrap(p), c: NoCount }
}

fn main() {
    let x = by(vec![1, 2], Eq1);
    println!("{:?}", x);
    let y: By<&str, u16> = by("s", 7);
    println!("{:?} {}", y.f, y.iter);
}
