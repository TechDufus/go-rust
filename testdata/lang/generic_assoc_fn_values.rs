// Associated fns of a generic type used as fn values without type arguments
// (`.map(Bucket::key_ref)`), directly, through a partial alias
// (`type Bucket<T> = inner::Bucket<T, ()>`), and with `_` holes
// (`inner::Bucket::<_, ()>::key`): the missing arguments come from the item.
mod plain {
    struct Bucket<K, V> {
        key: K,
        value: V,
    }

    impl<K, V> Bucket<K, V> {
        fn key_ref(&self) -> &K {
            &self.key
        }
        fn refs(&self) -> (&K, &V) {
            (&self.key, &self.value)
        }
        fn key(self) -> K {
            self.key
        }
    }

    struct Iter<'a, T> {
        iter: std::slice::Iter<'a, Bucket<T, ()>>,
    }

    impl<'a, T> Iterator for Iter<'a, T> {
        type Item = &'a T;
        fn next(&mut self) -> Option<&'a T> {
            self.iter.next().map(Bucket::key_ref)
        }
    }

    pub fn run() {
        let v = vec![Bucket { key: 3u32, value: () }, Bucket { key: 4, value: () }];
        let it = Iter { iter: v.iter() };
        let keys: Vec<&u32> = it.collect();
        println!("{:?}", keys);
        let w = vec![Bucket { key: "a", value: 1i64 }, Bucket { key: "b", value: 2 }];
        let pairs: Vec<(&&str, &i64)> = w.iter().map(Bucket::refs).collect();
        println!("{:?}", pairs);
        let owned: Vec<&str> = w.into_iter().map(Bucket::key).collect();
        println!("{:?}", owned);
    }
}

mod alias {
    mod inner {
        pub struct Bucket<K, V> {
            pub key: K,
            pub value: V,
        }

        impl<K, V> Bucket<K, V> {
            pub fn key_ref(&self) -> &K {
                &self.key
            }
            pub fn key(self) -> K {
                self.key
            }
        }
    }

    type Bucket<T> = inner::Bucket<T, ()>;

    struct Iter<'a, T> {
        iter: std::slice::Iter<'a, Bucket<T>>,
    }

    impl<'a, T> Iterator for Iter<'a, T> {
        type Item = &'a T;
        fn next(&mut self) -> Option<&'a T> {
            self.iter.next().map(Bucket::key_ref)
        }
    }

    fn first<T>(v: &[Bucket<T>]) -> Option<&T> {
        v.first().map(Bucket::key_ref)
    }

    pub fn run() {
        let v: Vec<Bucket<u32>> = vec![inner::Bucket { key: 3, value: () }, inner::Bucket { key: 4, value: () }];
        let keys: Vec<&u32> = Iter { iter: v.iter() }.collect();
        println!("{:?} {:?}", keys, first(&v));
        let owned: Vec<u32> = v.into_iter().map(Bucket::key).collect();
        println!("{:?}", owned);
    }
}

mod infer_holes {
    mod inner {
        pub struct Bucket<K, V> {
            pub key: K,
            pub value: V,
        }

        impl<K, V> Bucket<K, V> {
            pub fn key_ref(&self) -> &K {
                &self.key
            }
            pub fn key(self) -> K {
                self.key
            }
        }
    }

    type Bucket<T> = inner::Bucket<T, ()>;

    struct Iter<'a, T> {
        iter: std::slice::Iter<'a, Bucket<T>>,
    }

    impl<'a, T> Iterator for Iter<'a, T> {
        type Item = &'a T;
        fn next(&mut self) -> Option<&'a T> {
            self.iter.next().map(inner::Bucket::<_, ()>::key_ref)
        }
    }

    fn first<T>(v: &[Bucket<T>]) -> Option<&T> {
        v.first().map(inner::Bucket::<_, ()>::key_ref)
    }

    pub fn run() {
        let v: Vec<Bucket<u32>> = vec![inner::Bucket { key: 3, value: () }, inner::Bucket { key: 4, value: () }];
        let keys: Vec<&u32> = Iter { iter: v.iter() }.collect();
        println!("{:?} {:?}", keys, first(&v));
        let owned: Vec<u32> = v.into_iter().map(inner::Bucket::<_, ()>::key).collect();
        println!("{:?}", owned);
    }
}

fn main() {
    plain::run();
    alias::run();
    infer_holes::run();
}
