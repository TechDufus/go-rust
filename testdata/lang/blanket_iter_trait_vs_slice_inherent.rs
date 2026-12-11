// A user trait blanket-implemented for every Iterator (itertools chunks)
// applies to iterator receivers (`v.iter().chunks(2)`); on a real Vec the
// slice inherent method reached by deref wins (`v.chunks(3)`).
struct IntoChunks<I> {
    it: I,
    n: usize,
}

trait Tools: Iterator {
    fn chunks(self, n: usize) -> IntoChunks<Self>
    where
        Self: Sized,
    {
        IntoChunks { it: self, n }
    }
}
impl<T: Iterator + ?Sized> Tools for T {}

fn main() {
    let v = vec![3, 1, 4, 1, 5, 9, 2, 6];
    println!("{:?}", v.chunks(3).map(|c| c.iter().sum::<i32>()).collect::<Vec<_>>());
    let c = v.iter().chunks(2);
    println!("{}", c.n);
}
