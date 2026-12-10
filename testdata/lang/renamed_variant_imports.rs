// Enum variants imported under another name (`use Result::{Err as Break,
// Ok as Continue}`, itertools fold_while) work in patterns and expressions:
// tuple, unit and struct variants, std and user enums, fn-local and module uses.
#[derive(Debug)]
enum FoldWhile<T> {
    Continue(T),
    Done(T),
}

#[derive(Debug)]
pub enum Shape {
    Dot,
    Line(u8),
    Rect { w: u8, h: u8 },
}

use Shape::{Dot as Point, Line as Segment, Rect as Box2};

fn fold_while<I: Iterator<Item = i32>>(it: &mut I, init: i32, mut f: impl FnMut(i32, i32) -> FoldWhile<i32>) -> FoldWhile<i32> {
    use Result::{Err as Break, Ok as Continue};
    let result = it.try_fold(init, |acc, v| match f(acc, v) {
        FoldWhile::Continue(acc) => Continue(acc),
        FoldWhile::Done(acc) => Break(acc),
    });
    match result {
        Continue(acc) => FoldWhile::Continue(acc),
        Break(acc) => FoldWhile::Done(acc),
    }
}

fn classify(o: Option<u8>) -> u8 {
    use Option::{None as Nothing, Some as Just};
    match o {
        Just(x) if x > 5 => x * 2,
        Just(x) => x,
        Nothing => 0,
    }
}

fn area(s: &Shape) -> u32 {
    match s {
        Point => 0,
        Segment(n) => *n as u32,
        Box2 { w, h } => *w as u32 * *h as u32,
    }
}

fn main() {
    let r = fold_while(&mut (0..5), 0, |a, x| if a > 3 { FoldWhile::Done(a) } else { FoldWhile::Continue(a + x) });
    println!("{:?}", r);
    let r2 = fold_while(&mut (0..3), 0, |a, x| FoldWhile::Continue(a + x));
    println!("{:?}", r2);
    println!("{} {} {}", classify(Some(7)), classify(Some(2)), classify(None));
    let shapes = [Point, Segment(4), Box2 { w: 3, h: 5 }];
    for s in &shapes {
        println!("{:?} {}", s, area(s));
    }
}
