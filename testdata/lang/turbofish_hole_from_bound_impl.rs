// `.collect::<Vec<_>>()` on a user parallel-iterator trait with
// `C: FromPar<Self::Item>` (rayon's par_mergesort): the hole comes from the
// impl `FromPar<T> for Vec<T>`; `type Item = F::Output` with F a closure.
trait ParIter: Sized {
    type Item;
    fn items(self) -> Vec<Self::Item>;
    fn map<F, R>(self, f: F) -> Map<Self, F>
    where
        F: Fn(Self::Item) -> R,
    {
        Map { base: self, f }
    }
    fn enumerate(self) -> Enumerate<Self> {
        Enumerate { base: self }
    }
    fn collect<C>(self) -> C
    where
        C: FromPar<Self::Item>,
    {
        C::from_par(self)
    }
}

trait FromPar<T> {
    fn from_par<I: ParIter<Item = T>>(it: I) -> Self;
}

impl<T> FromPar<T> for Vec<T> {
    fn from_par<I: ParIter<Item = T>>(it: I) -> Self {
        it.items()
    }
}

struct Chunks<'a> {
    v: &'a mut [i32],
    n: usize,
}

impl<'a> ParIter for Chunks<'a> {
    type Item = &'a mut [i32];
    fn items(self) -> Vec<&'a mut [i32]> {
        self.v.chunks_mut(self.n).collect()
    }
}

struct Enumerate<B> {
    base: B,
}

impl<B: ParIter> ParIter for Enumerate<B> {
    type Item = (usize, B::Item);
    fn items(self) -> Vec<(usize, B::Item)> {
        self.base.items().into_iter().enumerate().collect()
    }
}

struct Map<B, F> {
    base: B,
    f: F,
}

impl<B: ParIter, F: Fn(B::Item) -> R, R> ParIter for Map<B, F> {
    type Item = F::Output;
    fn items(self) -> Vec<F::Output> {
        let f = self.f;
        self.base.items().into_iter().map(|x| f(x)).collect()
    }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum MR {
    Sorted,
    Desc,
}

fn ms<T: PartialOrd>(c: &mut [T], is_less: &dyn Fn(&T, &T) -> bool) -> MR {
    if c.len() > 1 && is_less(&c[1], &c[0]) { MR::Desc } else { MR::Sorted }
}

fn sort<T: PartialOrd, F: Fn(&T, &T) -> bool>(v: &mut [T], is_less: F) {
    let mut iter = {
        let is_less = &is_less;
        Chunks2 { v, n: 2 }
            .enumerate()
            .map(move |(i, chunk)| {
                let l = 2 * i;
                (l, l + chunk.len(), ms(chunk, is_less))
            })
            .collect::<Vec<_>>()
            .into_iter()
            .peekable()
    };
    println!("{:?}", iter.peek().map(|p| p.2));
    while let Some((a, mut b, res)) = iter.next() {
        if res != MR::Sorted {
            b += 0;
        }
        println!("{} {} {:?}", a, b, res);
    }
}

struct Chunks2<'a, T> {
    v: &'a mut [T],
    n: usize,
}

impl<'a, T> ParIter for Chunks2<'a, T> {
    type Item = &'a mut [T];
    fn items(self) -> Vec<&'a mut [T]> {
        self.v.chunks_mut(self.n).collect()
    }
}

fn main() {
    let mut v = vec![5, 3, 9, 1, 7];
    let mut iter = Chunks { v: &mut v, n: 2 }
        .enumerate()
        .map(move |(i, chunk)| {
            let l = 2 * i;
            (l, l + chunk.len(), chunk.iter().sum::<i32>() > 6)
        })
        .collect::<Vec<_>>()
        .into_iter()
        .peekable();
    println!("{:?}", iter.peek());
    while let Some((a, b, big)) = iter.next() {
        println!("{} {} {}", a, b, big);
    }
    let mut w = vec![5, 3, 9, 1, 7];
    sort(&mut w, |a, b| a < b);
}
