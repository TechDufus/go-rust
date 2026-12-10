// `impl<T> Pick<T> for Vec<usize>`: T is not in the self type; a method call
// infers it from the method's own bound `I: Iterator<Item = T>` (itertools PoolIndex).
struct Buf<I: Iterator> {
    items: Vec<I::Item>,
}

trait Pick<T> {
    type Item;
    fn pick<I: Iterator<Item = T>>(&self, pool: &Buf<I>) -> Self::Item
    where
        T: Clone;
}

impl<T> Pick<T> for Vec<usize> {
    type Item = Vec<T>;
    fn pick<I: Iterator<Item = T>>(&self, pool: &Buf<I>) -> Vec<T>
    where
        T: Clone,
    {
        self.iter().map(|&i| pool.items[i].clone()).collect()
    }
}

fn main() {
    let b: Buf<std::ops::RangeInclusive<i32>> = Buf { items: (1..=4).collect() };
    let idx = vec![0usize, 2];
    let got: Option<Vec<i32>> = Some(idx.pick(&b));
    println!("{:?}", got);
    let words: Buf<std::vec::IntoIter<String>> = Buf { items: vec!["a".to_string(), "b".into()] };
    println!("{:?}", vec![1usize, 1, 0].pick(&words));
}
