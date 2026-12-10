// Type paths and calls through them: a renamed std import (`use core::slice::Iter
// as SliceIter`), a `core::iter::Chain` field over user iterators, UFCS calls
// through a type parameter / Self / derived impl / `<T as Trait>::`, unsigned
// div_ceil, and Vec/String try_reserve with capacity overflow.
mod renamed_slice_iter {
    use core::slice::Iter as SliceIter;

    struct Bucket<K, V> {
        key: K,
        value: V,
    }

    impl<K, V> Bucket<K, V> {
        fn refs(&self) -> (&K, &V) {
            (&self.key, &self.value)
        }
    }

    struct Iter<'a, K, V> {
        iter: SliceIter<'a, Bucket<K, V>>,
    }

    impl<'a, K, V> Iterator for Iter<'a, K, V> {
        type Item = (&'a K, &'a V);
        fn next(&mut self) -> Option<Self::Item> {
            self.iter.next().map(Bucket::refs)
        }
    }

    pub fn run() {
        let v = vec![Bucket { key: 1u32, value: "a" }, Bucket { key: 2, value: "b" }];
        let it = Iter { iter: v.iter() };
        for (k, val) in it {
            println!("{} {}", k, val);
        }
    }
}

mod chain_field_and_ufcs {
    use core::iter::Chain;

    fn equal<'a, K: Eq>(key: &'a K, entries: &'a [K]) -> impl Fn(&usize) -> bool + 'a {
        move |&i| K::eq(key, &entries[i])
    }

    fn same<T: PartialEq>(a: &T, b: &T) -> bool {
        T::eq(a, b) && !T::ne(a, b)
    }

    struct Evens<'a> {
        v: &'a [u32],
        i: usize,
    }

    impl<'a> Iterator for Evens<'a> {
        type Item = &'a u32;
        fn next(&mut self) -> Option<&'a u32> {
            while self.i < self.v.len() {
                self.i += 1;
                if self.v[self.i - 1] % 2 == 0 {
                    return Some(&self.v[self.i - 1]);
                }
            }
            None
        }
    }

    struct Both<'a> {
        iter: Chain<Evens<'a>, Evens<'a>>,
    }

    impl<'a> Iterator for Both<'a> {
        type Item = &'a u32;
        fn next(&mut self) -> Option<&'a u32> {
            self.iter.next()
        }
    }

    pub fn run() {
        let v = vec![3u32, 4, 5];
        let f = equal(&4u32, &v);
        println!("{} {}", f(&0), f(&1));
        println!("{} {}", same(&"a", &"a"), same(&1.5, &2.0));
        let a = [1u32, 2, 4];
        let b = [6u32, 7];
        let both = Both { iter: Evens { v: &a, i: 0 }.chain(Evens { v: &b, i: 0 }) };
        let got: Vec<&u32> = both.collect();
        println!("{:?}", got);
    }
}

mod ufcs_forms {
    #[derive(PartialEq)]
    struct P(u8);

    pub fn run() {
        println!("{}", i32::eq(&1, &1));
        println!("{}", PartialEq::eq(&2u8, &3u8));
        println!("{}", <str as PartialEq>::eq("a", "a"));
        println!("{}", P::eq(&P(1), &P(1)));
        println!("{}", u64::max(3, 9));
    }
}

mod div_ceil {
    pub fn run() {
        for (a, b) in [(7usize, 2usize), (8, 2), (0, 5), (usize::MAX, 2), (1, 1)] {
            print!("{} ", a.div_ceil(b));
        }
        println!();
        println!("{} {}", 255u8.div_ceil(16), 1000u64.div_ceil(3));
    }
}

mod try_reserve {
    use std::collections::TryReserveError;

    fn grow(v: &mut Vec<u32>, n: usize) -> Result<usize, TryReserveError> {
        v.try_reserve_exact(n)?;
        Ok(v.capacity())
    }

    pub fn run() {
        let mut v: Vec<u32> = vec![1, 2];
        println!("{:?}", v.try_reserve(10).is_ok());
        println!("{}", grow(&mut v, 3).unwrap() >= 5);
        let e = v.try_reserve(usize::MAX).unwrap_err();
        println!("{:?}", e);
        println!("{}", e);
        println!("{:?}", v.try_reserve_exact(usize::MAX / 4).is_err());
        println!("{:?}", v.try_reserve_exact(usize::MAX / 8).is_err());
        let mut s = String::from("ab");
        println!("{:?} {}", s.try_reserve(4).is_ok(), s.len());
        let mut z: Vec<()> = Vec::new();
        println!("{:?}", z.try_reserve(usize::MAX).is_ok());
    }
}

fn main() {
    renamed_slice_iter::run();
    chain_field_and_ufcs::run();
    ufcs_forms::run();
    div_ceil::run();
    try_reserve::run();
}
