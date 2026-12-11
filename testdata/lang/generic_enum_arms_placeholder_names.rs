// A closure `|&x| if c { Either::Left(x) } else { Either::Right(x) }` passed
// where nothing fixes L or R up front (itertools partition_map): the arms are
// `Either<i32, ?>` and `Either<?, i32>`, distinct placeholders that merge into
// `Either<i32, i32>` (the Right payload must not be lost).
#[derive(Debug)]
enum Either<L, R> {
    Left(L),
    Right(R),
}

trait Its: Iterator {
    fn partition_map<A, B, F, L, R>(self, mut predicate: F) -> (A, B)
    where
        Self: Sized,
        F: FnMut(Self::Item) -> Either<L, R>,
        A: Default + Extend<L>,
        B: Default + Extend<R>,
    {
        let mut left = A::default();
        let mut right = B::default();
        self.for_each(|val| match predicate(val) {
            Either::Left(v) => left.extend(Some(v)),
            Either::Right(v) => right.extend(Some(v)),
        });
        (left, right)
    }
}
impl<T: Iterator> Its for T {}

fn main() {
    let v = vec![3, 1, 4, 1, 5, 9, 2, 6];
    let (even, odd): (Vec<i32>, Vec<i32>) = v.iter().partition_map(|&x| if x % 2 == 0 { Either::Left(x) } else { Either::Right(x) });
    println!("{:?} {:?}", even, odd);
}
