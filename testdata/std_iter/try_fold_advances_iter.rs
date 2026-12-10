// `try_fold` on an iterator held in a place (a `&mut` field, a local) consumes
// the items it read, up to and including the one that broke out (itertools
// CoalesceBy / dedup).
struct Co<I: Iterator> {
    iter: I,
    last: Option<Option<I::Item>>,
}

impl<I: Iterator> Iterator for Co<I>
where
    I::Item: PartialEq,
{
    type Item = I::Item;
    fn next(&mut self) -> Option<I::Item> {
        let Self { iter, last } = self;
        let init = match last {
            Some(elt) => elt.take(),
            None => {
                *last = Some(None);
                iter.next()
            }
        }?;
        Some(
            iter.try_fold(init, |accum, next| {
                if accum == next {
                    Ok(accum)
                } else {
                    *last = Some(Some(next));
                    Err(accum)
                }
            })
            .unwrap_or_else(|x| x),
        )
    }
}

fn main() {
    let v = vec![1, 1, 2, 3, 3, 3, 4];
    let c = Co { iter: v.clone().into_iter(), last: None };
    println!("{:?}", c.take(10).collect::<Vec<_>>());
    let d = Co { iter: v.iter(), last: None };
    let mut it = v.iter();
    let r: Result<i32, i32> = it.try_fold(0, |a, &x| if a + x > 3 { Err(a) } else { Ok(a + x) });
    println!("{:?} {:?}", r, it.as_slice());
    let mut owned = vec![5, 6, 7, 8].into_iter();
    let s: Option<i32> = owned.try_fold(0, |a, x| if x == 7 { None } else { Some(a + x) });
    println!("{:?} {:?}", s, owned.collect::<Vec<_>>());
    let mut all = [1u8, 2].iter();
    println!("{:?} {:?}", all.try_fold(0u8, |a, &x| a.checked_add(x)), all.next());
    println!("{:?}", d.take(10).collect::<Vec<_>>());
}
