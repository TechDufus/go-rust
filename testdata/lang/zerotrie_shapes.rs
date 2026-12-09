// Shapes zerotrie relies on: an impl const param resolved in a method's signature
// and constructor (`impl<const K: usize> B<K, M> { fn f(&self) -> B<K, u8> }`),
// Result/Option inspect, Vec::append moving elements (dropped once, other keeps
// capacity), a nested `let w = if c { w } else { .. }` not hinting the binding
// with the function's return type, a const item as a const generic argument,
// and `B::new([M(1), M(2)])` inferring both T and N from an array argument.
use std::collections::VecDeque;

mod impl_const_ctor {
    #![allow(dead_code)]
    use super::*;
    #[derive(Debug, Clone, Copy)]
    struct Meta(u8);

    struct Builder<const N: usize, T> {
        data: [T; N],
        len: usize,
    }

    impl<const N: usize, T: Copy> Builder<N, T> {
        const fn new_empty(data: [T; N], len: usize) -> Self {
            Self { data, len }
        }
    }

    impl<const K: usize> Builder<K, Meta> {
        const fn to_bytes(&self) -> Builder<K, u8> {
            let mut out = Builder::new_empty([0; K], K);
            let mut i = 0;
            while i < K {
                out.data[i] = self.data[i].0 + 1;
                i += 1;
            }
            out
        }
    }

    pub fn run() {
        let b = Builder::<3, Meta>::new_empty([Meta(1), Meta(2), Meta(3)], 3);
        let bytes = b.to_bytes();
        println!("{:?} {}", bytes.data, bytes.len);

        let r: Result<u32, String> = Err("bad".to_string());
        let r = r.inspect(|v| println!("ok {}", v)).inspect_err(|e| println!("err {}", e));
        let o = Some(4u8).inspect(|v| println!("some {}", v));
        let n: Option<u8> = None;
        let n = n.inspect(|v| println!("never {}", v));
        let k: Result<u32, String> = Ok(7);
        let k = k.inspect(|v| println!("ok {}", v)).inspect_err(|e| println!("never {}", e));
        println!("{:?} {:?} {:?} {:?}", r, o, n, k);
    }
}

mod impl_const_tail {
    #![allow(dead_code)]
    use super::*;
    #[derive(Clone, Copy)]
    struct M(u8);

    struct B<const N: usize, T> {
        data: [T; N],
    }

    impl<const N: usize, T: Copy> B<N, T> {
        fn new(data: [T; N]) -> Self {
            Self { data }
        }
    }

    impl<const K: usize> B<K, M> {
        fn bytes(&self) -> B<K, u8> {
            let out = B::new([0; K]);
            out
        }
        fn bytes_lit(&self) -> B<K, u8> {
            let out = B::new([7u8; K]);
            out
        }
    }

    pub fn run() {
        let b = B::new([M(1), M(2)]);
        println!("{:?} {:?} {}", b.bytes().data, b.bytes_lit().data, b.data[1].0);
    }
}

mod vec_append {
    #![allow(dead_code)]
    use super::*;

    struct N(u8);
    impl Drop for N {
        fn drop(&mut self) {
            println!("drop {}", self.0);
        }
    }

    pub fn run() {
        let mut a = vec![1u8, 2];
        let mut b = vec![3u8, 4, 5];
        a.append(&mut b);
        println!("{:?} {:?} {}", a, b, b.capacity() >= 3);
        b.push(9);
        println!("{:?}", b);
        let mut s = vec![String::from("x")];
        let mut t = vec![String::from("y"), String::from("z")];
        s.append(&mut t);
        println!("{:?} {}", s, t.len());
        let mut n = vec![N(1)];
        let mut m = vec![N(2), N(3)];
        n.append(&mut m);
        println!("moved {} {}", n.len(), m.len());
        drop(m);
        println!("after m");
        drop(n);
        let mut d: VecDeque<u32> = VecDeque::new();
        d.push_back(1);
        let mut e: VecDeque<u32> = (2..4).collect();
        d.append(&mut e);
        println!("{:?} {}", d, e.len());
    }
}

mod nested_tail_hint {
    #![allow(dead_code)]
    use super::*;
    fn varint(b: u8, t: &[u8]) -> (usize, &[u8]) {
        (b as usize + t.len(), t)
    }

    fn get(mut trie: &[u8], mut ascii: &[u8]) -> Option<usize> {
        loop {
            let (b, rest) = trie.split_first()?;
            trie = rest;
            let x;
            (x, trie) = varint(*b, trie);
            if let Some((c, temp)) = ascii.split_first() {
                let (x, w) = if x >= 256 { (x & 0xff, x >> 8) } else { (x, 0) };
                let w = if *c == 0 { w } else { w & 0x3 };
                let x = if x == 0 { 256 } else { x };
                let search: &[u8];
                (search, trie) = trie.split_at(x.min(trie.len()));
                let i = search.binary_search(c).ok()?;
                trie = &trie[(i + w).min(trie.len())..];
                ascii = temp;
                continue;
            } else {
                return Some(x);
            }
        }
    }

    pub fn run() {
        println!("{:?}", get(&[1, 2, 3, 4], &[]));
        println!("{:?}", get(&[3, 1, 2, 3, 9, 9], &[2]));
        println!("{:?}", get(&[3, 1, 2, 3], &[7]));
    }
}

mod const_item_arg {
    #![allow(dead_code)]
    use super::*;
    const MAX: usize = 4;

    struct B<const N: usize, T> {
        full: [T; N],
        start: usize,
    }

    impl<const N: usize, T> B<N, T> {
        const fn from_manual(full: [T; N], start: usize) -> Self {
            Self { full, start }
        }
    }

    const fn meta(value: usize) -> B<MAX, u8> {
        let mut result = [0; MAX];
        let mut i = MAX - 1;
        let mut value = value;
        loop {
            if value < 32 {
                result[i] = value as u8;
                break;
            }
            result[i] = (value as u8) & 0x7f;
            value >>= 7;
            i -= 1;
        }
        B::from_manual(result, i)
    }

    fn idx() -> usize {
        let mut a = [0; 3];
        a[1] = 7u16;
        a.iter().map(|&x| x as usize).sum()
    }

    pub fn run() {
        let b = meta(300);
        println!("{:?} {}", b.full, b.start);
        println!("{}", idx());
    }
}

mod array_arg_consts {
    #![allow(dead_code)]
    use super::*;
    #[derive(Clone, Copy, Debug)]
    struct M(u8);

    struct B<const N: usize, T> {
        data: [T; N],
    }

    impl<const N: usize, T: Copy> B<N, T> {
        fn new(data: [T; N]) -> Self {
            Self { data }
        }
    }

    pub fn run() {
        let b = B::new([M(1), M(2)]);
        println!("{:?} {}", b.data, b.data[1].0);
        let c = B::new([1u16, 2, 3]);
        println!("{:?}", c.data);
    }
}

fn main() {
    impl_const_ctor::run();
    impl_const_tail::run();
    vec_append::run();
    nested_tail_hint::run();
    const_item_arg::run();
    array_arg_consts::run();
}
