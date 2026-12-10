// A generic fn returning `impl Fn(&(K, V)) -> bool` takes K and V from the
// expected `&dyn Fn(&(String, u32)) -> bool` (hashbrown's equivalent_key); a
// `Q: AsRef<[u8]>` with Q = String picks the bytes impl.
use std::borrow::Borrow;

trait Equivalent<K: ?Sized> {
    fn equivalent(&self, key: &K) -> bool;
}
impl<Q: ?Sized, K: ?Sized> Equivalent<K> for Q
where
    Q: Eq,
    K: Borrow<Q>,
{
    fn equivalent(&self, key: &K) -> bool {
        PartialEq::eq(self, key.borrow())
    }
}

fn equivalent_key<Q, K, V>(k: &Q) -> impl Fn(&(K, V)) -> bool + '_
where
    Q: Equivalent<K> + ?Sized,
{
    move |x| k.equivalent(&x.0)
}

fn make_hasher<Q, V, S>(s: &S) -> impl Fn(&(Q, V)) -> u64 + '_
where
    Q: AsRef<[u8]>,
    S: Fn(&[u8]) -> u64,
{
    move |val| s(val.0.as_ref())
}

fn find<T>(items: &[T], eq: &dyn Fn(&T) -> bool) -> Option<usize> {
    items.iter().position(|x| eq(x))
}

fn main() {
    let items = vec![(String::from("a"), 1u32), (String::from("b"), 2)];
    println!("{:?}", find(&items, &equivalent_key("b")));
    println!("{:?}", find(&items, &equivalent_key(&String::from("z"))));
    let h = |b: &[u8]| b.iter().map(|&x| x as u64).sum::<u64>();
    let f = make_hasher::<String, u32, _>(&h);
    println!("{}", f(&items[1]));
}
