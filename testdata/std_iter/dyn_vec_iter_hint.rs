// A vec! of unsuffixed literals moved into a `dyn Iterator<Item = X>`
// (`Box::new(v.into_iter())`, `&mut v.into_iter()`) holds X.
fn take(mut t: Box<dyn DoubleEndedIterator<Item = isize>>) {
    println!("{:?} {:?} {:?}", t.next(), t.next_back(), t.next());
}
fn take_it(t: &mut dyn Iterator<Item = u8>) {
    println!("{:?} {:?}", t.next(), t.next());
}
fn main() {
    let v = vec![1, 2, 3, 4, 5, 6];
    take(Box::new(v.into_iter()));
    let w: Vec<u8> = vec![7, 8, 9];
    take_it(&mut w.into_iter());

}
