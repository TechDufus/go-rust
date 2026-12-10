// `&mut slice::Iter` passed as `I: IntoIterator`: into_iter hands back the
// borrow, so items taken through it are gone from the source (itertools
// TupleCollect::collect_from_iter_no_buf); `Iter::as_slice`.
fn take2<I: IntoIterator<Item = A>, A>(iter: I) -> Option<(A, A)> {
    let mut iter = iter.into_iter();
    Some((iter.next()?, iter.next()?))
}

struct W<'a> {
    it: std::slice::Iter<'a, i32>,
}

fn main() {
    let v = [1, 2, 3, 4, 5];
    let mut w = W { it: v.iter() };
    println!("{:?}", take2(&mut w.it));
    println!("{:?}", take2(&mut w.it));
    println!("{:?}", take2(&mut w.it));
    println!("{:?}", w.it.next());
    let mut it = v.iter();
    println!("{:?} {:?}", take2(&mut it), it.as_slice());
}
