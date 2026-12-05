// User trait methods on Vec win over [T] methods reached by autoderef;
// inherent methods of the receiver type win over user trait methods.
trait Total {
    fn sum(&self) -> i32;
    fn first(&self) -> i32;
    fn map(&self) -> i32;
}
impl Total for Vec<i32> {
    fn sum(&self) -> i32 {
        100
    }
    fn first(&self) -> i32 {
        200
    }
    fn map(&self) -> i32 {
        300
    }
}

trait Lengthy {
    fn len(&self) -> usize;
}
impl Lengthy for [u8] {
    fn len(&self) -> usize {
        99
    }
}

trait Iterable {
    type Iter<'a>: Iterator<Item = &'a i32>
    where
        Self: 'a;
    fn iter<'a>(&'a self) -> Self::Iter<'a>;
}
impl Iterable for [i32] {
    type Iter<'a> = std::slice::Iter<'a, i32>;
    fn iter<'a>(&'a self) -> Self::Iter<'a> {
        // Inherent [T]::iter, not a recursive call.
        self.iter()
    }
}

fn main() {
    let v = vec![1, 2, 3];
    println!("{} {} {}", v.sum(), v.first(), v.map());
    println!("{}", Total::first(&v));
    let b: &[u8] = &[1, 2, 3];
    println!("{} {}", b.len(), Lengthy::len(b));
    let s: &[i32] = &v;
    println!("{:?}", Iterable::iter(s).collect::<Vec<_>>());
}
