// A blanket trait method called on a slice view (`a[..].eqv(..)`): Self is
// `[T]` even though the place is a mutable view of the array, and a generic
// `Option<&V>` result with V = `&str` is returned from an `Option<&&str>`
// (equivalent crate's find).
trait Eqv<K: ?Sized> {
    fn eqv(&self, k: &K) -> bool;
}
impl<Q: ?Sized + PartialEq, K: ?Sized + std::borrow::Borrow<Q>> Eqv<K> for Q {
    fn eqv(&self, k: &K) -> bool {
        PartialEq::eq(self, k.borrow())
    }
}

// A `&mut self` method on `[T]` keeps the mutable view (hashbrown's
// `ctrl_slice().fill_empty()`).
trait Fill {
    fn fill_with_v(&mut self, v: u8);
    fn clear_all(&mut self) {
        self.fill_with_v(0);
    }
}
impl Fill for [u8] {
    fn fill_with_v(&mut self, v: u8) {
        for x in self.iter_mut() {
            *x = v;
        }
    }
}

fn view(b: &mut Vec<u8>) -> &mut [u8] {
    &mut b[1..]
}

fn find<'m, V>(items: &'m [(u32, V)], id: u32) -> Option<&'m V> {
    items.iter().find(|(k, _)| *k == id).map(|(_, v)| v)
}

fn main() {
    println!("{}", [1, 2][..].eqv(&vec![1, 2]));
    let a = [3, 4];
    println!("{}", a[..].eqv(&vec![3, 5]));
    let items = vec![(1, "one"), (2, "two")];
    println!("{:?} {:?}", find(&items, 2), find(&items, 3));
    let mut b = vec![5u8, 6, 7];
    view(&mut b).fill_with_v(9);
    println!("{:?}", b);
    view(&mut b).clear_all();
    println!("{:?}", b);
}
