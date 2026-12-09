// itertools' shape: an extension trait over Iterator whose methods share
// names with Vec's (`dedup`) applies to vec::IntoIter, and `x.clone()` on an
// `I::Item = &T` copies the reference.
struct Dedup<I: Iterator> {
    it: I,
    last: Option<I::Item>,
}

impl<I: Iterator> Iterator for Dedup<I>
where
    I::Item: PartialEq + Clone,
{
    type Item = I::Item;
    fn next(&mut self) -> Option<I::Item> {
        loop {
            let x = self.it.next()?;
            if self.last.as_ref() != Some(&x) {
                self.last = Some(x.clone());
                return Some(x);
            }
        }
    }
}

trait Tools: Iterator {
    fn sorted(self) -> std::vec::IntoIter<Self::Item>
    where
        Self: Sized,
        Self::Item: Ord,
    {
        let mut v: Vec<Self::Item> = self.collect();
        v.sort();
        v.into_iter()
    }
    fn dedup(self) -> Dedup<Self>
    where
        Self: Sized,
    {
        Dedup { it: self, last: None }
    }
    fn collect_vec(self) -> Vec<Self::Item>
    where
        Self: Sized,
    {
        self.collect()
    }
}

impl<T: Iterator> Tools for T {}

fn main() {
    let v = vec![3, 1, 4, 1, 5, 9, 2, 6, 1];
    println!("{:?}", v.iter().sorted().dedup().collect_vec());
    let it: std::vec::IntoIter<u8> = vec![2u8, 2, 3].into_iter();
    println!("{:?}", it.dedup().collect_vec());
}
