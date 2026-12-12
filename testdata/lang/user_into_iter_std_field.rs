// A struct field typed std's `vec::IntoIter<T>` holds `v.into_iter()` even
// where a user type also implements IntoIterator (syn's Punctuated,
// clap's FlatSet): `gorust check` must keep std's nominal IntoIter type.
struct Bag<T> {
    items: Vec<T>,
}

impl<T> IntoIterator for Bag<T> {
    type Item = T;
    type IntoIter = std::vec::IntoIter<T>;
    fn into_iter(self) -> Self::IntoIter {
        self.items.into_iter()
    }
}

struct Held<T> {
    it: std::vec::IntoIter<T>,
}

fn hold<T>(v: Vec<T>) -> Held<T> {
    Held { it: v.into_iter() }
}

fn main() {
    let b = Bag { items: vec![1, 2, 3] };
    let s: i32 = b.into_iter().sum();
    let mut h = hold(vec!["a", "b"]);
    println!("{} {:?} {:?}", s, h.it.next(), h.it.len());
}
