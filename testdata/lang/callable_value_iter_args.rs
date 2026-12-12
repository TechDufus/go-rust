// Callables passed as values to iterator adapters (rayon's folders):
// `.map(self.map_op)` with `map_op: &F`, `.position(sep)` with `sep: &P`,
// `.find(op)` with `op: impl Fn`, and a user trait `find(&self, &P, usize,
// usize)` on `[T]` that must not shadow Iterator::find (arity differs).
trait Fissile<P> {
    fn find(&self, sep: &P, start: usize, end: usize) -> Option<usize>;
}

impl<T, P: Fn(&T) -> bool> Fissile<P> for [T] {
    fn find(&self, sep: &P, start: usize, end: usize) -> Option<usize> {
        self[start..end].iter().position(sep).map(|i| i + start)
    }
}

fn sink<R, I: IntoIterator<Item = R>>(i: I) -> Vec<R> {
    i.into_iter().collect()
}

struct MapF<'f, F> {
    map_op: &'f F,
}

impl<'f, F> MapF<'f, F> {
    fn run<T, R>(&self, v: Vec<T>) -> Vec<R>
    where
        F: Fn(T) -> R,
    {
        sink(v.into_iter().map(self.map_op))
    }
}

fn first<'a>(v: &'a [u64], op: impl Fn(&&'a u64) -> bool) -> Option<&'a u64> {
    v.iter().take_while(|x| **x < 9).find(op)
}

fn main() {
    let f = |i: i32| format!("s{}", i);
    let m = MapF { map_op: &f };
    println!("{:?}", m.run(vec![0, 1, 2]));
    let v = [3u64, 5, 7, 9, 5];
    println!("{:?} {:?}", first(&v, |x| **x > 4), first(&v, |x| **x > 8));
    let s: &[u64] = &v;
    println!("{:?}", s.find(&|x: &u64| *x == 7, 1, 4));
}
