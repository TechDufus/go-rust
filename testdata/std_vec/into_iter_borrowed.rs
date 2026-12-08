// IntoIterator on slices, arrays and borrowed collections: `&`/`&mut`
// receivers and slices yield references, owned arrays yield values.
fn sum_all(xs: &[u32]) -> u32 {
    xs.into_iter().copied().sum()
}
fn pick<T: Copy>(xs: &[T], i: usize) -> Option<T> {
    xs.into_iter().nth(i).copied()
}
fn main() {
    let v = vec![1u32, 2, 3];
    let s: &[u32] = &v;
    let doubled: Vec<u32> = s.into_iter().map(|x| x * 2).collect();
    println!("{} {:?} {:?}", sum_all(&v), doubled, pick(s, 1));
    let bytes: &[u8] = b"abc";
    for (i, b) in bytes.into_iter().enumerate() {
        print!("{}{} ", i, *b as char);
    }
    println!();
    let arr = [5, 6, 7];
    let owned: Vec<i32> = arr.into_iter().rev().collect();
    let refs: Vec<&i32> = (&arr).into_iter().collect();
    println!("{:?} {:?} {}", owned, refs, s.into_iter().len());
    let mut m = [1, 2];
    for x in (&mut m).into_iter() {
        *x += 10;
    }
    println!("{:?}", m);
}
