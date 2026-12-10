// A closure bound `F: FnOnce(Cursor) -> Res<(R, Cursor)>` through a one-argument
// `Result` alias with R unbound (syn ParseBuffer::step): R comes from the
// closure body, not from the hint.
type Res<T> = std::result::Result<T, String>;

#[derive(Debug, Clone, Copy)]
struct Cursor(u8);

#[derive(Debug)]
struct Lt(u8);

struct Buf {
    c: Cursor,
}

impl Cursor {
    fn lifetime(&self) -> Option<(Lt, Cursor)> {
        if self.0 > 0 { Some((Lt(self.0), Cursor(self.0 - 1))) } else { None }
    }
}

impl Buf {
    fn step<F, R>(&self, f: F) -> Res<R>
    where
        F: FnOnce(Cursor) -> Res<(R, Cursor)>,
    {
        f(self.c).map(|(r, _)| r)
    }
}

fn opt(b: &Buf) -> Option<Lt> {
    b.step(|cursor| match cursor.lifetime() {
        Some((lifetime, rest)) => Ok((Some(lifetime), rest)),
        None => Ok((None, cursor)),
    })
    .unwrap()
}

fn main() {
    println!("{:?} {:?}", opt(&Buf { c: Cursor(2) }), opt(&Buf { c: Cursor(0) }));
    let n: Res<u32> = Buf { c: Cursor(5) }.step(|c| Ok((c.0 as u32 * 2, c)));
    println!("{:?}", n);
}
