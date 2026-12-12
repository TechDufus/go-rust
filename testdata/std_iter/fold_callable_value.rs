// Iterator::fold with a callable value (`fold(None, &f)`, a generic `F`) calls
// it per item; `opt_fold(&op)` binds T through `&F: Fn(T, T) -> T`.
fn opt_fold<T>(op: impl Fn(T, T) -> T) -> impl Fn(Option<T>, T) -> Option<T> {
    move |opt_a, b| match opt_a {
        Some(a) => Some(op(a, b)),
        None => Some(b),
    }
}

fn fold_it<T, ID: Fn() -> T, F: Fn(T, u64) -> T>(v: Vec<u64>, id: ID, f: F) -> T {
    v.into_iter().fold(id(), f)
}

fn main() {
    let add = |a: u64, b: u64| a + b;
    let f = opt_fold(&add);
    println!("{:?}", f(None, 3));
    println!("{:?}", f(Some(1), 3));
    println!("{:?}", vec![3u64, 4, 5].into_iter().fold(None, &f));
    println!("{:?}", fold_it(vec![3, 4, 5], || None, opt_fold(&add)));
}
