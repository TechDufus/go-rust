// find / find_map / position / any / all on an iterator held in a place stop
// at the hit and leave the rest in it (itertools Positions::next).
struct Pos<'a> {
    iter: std::iter::Enumerate<std::slice::Iter<'a, i32>>,
}

impl<'a> Iterator for Pos<'a> {
    type Item = usize;
    fn next(&mut self) -> Option<usize> {
        self.iter.find_map(|(i, v)| (*v == 1).then_some(i))
    }
}

fn main() {
    let v = [3, 1, 4, 1, 5, 1];
    println!("{:?}", Pos { iter: v.iter().enumerate() }.collect::<Vec<_>>());
    let mut it = v.iter();
    println!("{:?} {:?}", it.find(|x| **x == 4), it.as_slice());
    println!("{:?} {:?}", it.position(|x| *x == 1), it.next());
    println!("{} {:?}", it.any(|x| *x > 100), it.next());
    let mut r = 0..10;
    println!("{} {:?}", r.all(|x| x < 3), r);
    let mut o = vec![10, 20, 30, 40].into_iter();
    println!("{:?} {:?}", o.find_map(|x| (x > 15).then(|| x * 2)), o.next());
}
