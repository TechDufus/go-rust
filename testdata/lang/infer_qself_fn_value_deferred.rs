// `self.fold(<_>::default, opt_fold(&op))` (rayon's reduce_with): `<_>::default`
// as a fn value is typed by `ID: Fn() -> T` once the later argument fixes T.
struct It(Vec<u64>);

impl It {
    fn fold<T, ID, F>(self, identity: ID, fold_op: F) -> T
    where
        ID: Fn() -> T,
        F: Fn(T, u64) -> T,
    {
        self.0.into_iter().fold(identity(), fold_op)
    }
}

fn opt_fold<T>(op: impl Fn(T, T) -> T) -> impl Fn(Option<T>, T) -> Option<T> {
    move |opt_a, b| match opt_a {
        Some(a) => Some(op(a, b)),
        None => Some(b),
    }
}

fn reduce_with<OP: Fn(u64, u64) -> u64>(it: It, op: OP) -> Option<u64> {
    it.fold(<_>::default, opt_fold(&op))
}

fn main() {
    println!("{:?}", reduce_with(It(vec![3, 4, 5]), |a, b| a + b));
    println!("{:?}", reduce_with(It(vec![]), |a, b| a * b));
    let z: fn() -> String = <_>::default;
    println!("{:?}", z());
}
