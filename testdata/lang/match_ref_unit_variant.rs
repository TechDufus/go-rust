// `match last { None => .. }` with `last: &mut Option<_>` (from a ref-mut
// destructure of self) tests the variant, it does not bind `None` (itertools coalesce).
struct Co<'a> {
    iter: std::slice::Iter<'a, i32>,
    last: Option<Option<&'a i32>>,
}

impl<'a> Co<'a> {
    fn next(&mut self) -> Option<&'a i32> {
        let Self { iter, last } = self;
        let init = match last {
            Some(elt) => elt.take(),
            None => {
                *last = Some(None);
                iter.next()
            }
        }?;
        Some(init)
    }
}

fn main() {
    let v = [1, 2, 3];
    let mut c = Co { iter: v.iter(), last: None };
    println!("{:?} {:?}", c.next(), c.last);
    c.last = Some(Some(&9));
    println!("{:?} {:?}", c.next(), c.last);
    println!("{:?} {:?}", c.next(), c.last);
}
