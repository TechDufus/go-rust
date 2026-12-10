// `Q::method(key, ..)` through a type parameter bound to str, String, and a
// primitive, for a blanket `&self` method (indexmap's Equivalent): the
// receiver argument keeps its reference; `(lo..hi).find(..)` over a range.
mod equivalent_blanket {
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

    struct Entry<K> {
        key: K,
    }

    fn finder<'a, K, Q: ?Sized + Equivalent<K>>(key: &'a Q, entries: &'a [Entry<K>]) -> impl Fn(&usize) -> bool + 'a {
        move |&i| Q::equivalent(key, &entries[i].key)
    }

    fn find<K, Q: ?Sized + Equivalent<K>>(key: &Q, entries: &[Entry<K>]) -> Option<usize> {
        let f = finder(key, entries);
        (0..entries.len()).find(|i| f(i))
    }

    pub fn run() {
        let e = vec![Entry { key: "x" }, Entry { key: "y" }];
        println!("{:?} {:?}", find("y", &e), find("z", &e));
        let s = vec![Entry { key: String::from("a") }, Entry { key: String::from("b") }];
        println!("{:?}", find("a", &s));
        let n = vec![Entry { key: 5u8 }];
        println!("{:?}", find(&5u8, &n));
    }
}

mod prim_self_ref {
    trait Equiv<K: ?Sized> {
        fn equiv(&self, key: &K) -> bool;
    }

    impl<Q: PartialEq + ?Sized> Equiv<Q> for Q {
        fn equiv(&self, key: &Q) -> bool {
            self == key
        }
    }

    fn direct<Q: Equiv<Q>>(key: &Q, other: &Q) -> bool {
        Q::equiv(key, other)
    }

    fn method<Q: Equiv<Q>>(key: &Q, other: &Q) -> bool {
        key.equiv(other)
    }

    fn closure<'a, Q: Equiv<Q>>(key: &'a Q) -> impl Fn(&Q) -> bool + 'a {
        move |o| Q::equiv(key, o)
    }

    pub fn run() {
        println!("{} {}", direct(&5u8, &5), method(&5u8, &6));
        println!("{} {}", closure(&7u8)(&7), closure(&"a")(&"b"));
    }
}

fn main() {
    equivalent_blanket::run();
    prim_self_ref::run();
}
