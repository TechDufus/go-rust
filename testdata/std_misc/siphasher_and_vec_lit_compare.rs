// std::hash::SipHasher is SipHash-2-4 (DefaultHasher is 1-3); a vec! or array
// literal compared with a typed Vec takes its element type (`vec![17] == v`,
// `assert_eq!(vec![17], v)` with v: Vec<u8>).
#[allow(deprecated)]
mod siphasher {
use std::collections::hash_map::DefaultHasher;
use std::hash::{Hash, Hasher, SipHasher};

#[derive(Hash)]
struct P {
    id: u32,
    name: &'static str,
}

fn sip<T: Hash>(t: &T) -> u64 {
    let mut s = SipHasher::new();
    t.hash(&mut s);
    s.finish()
}

pub fn run() {
    println!("{}", SipHasher::new().finish());
    println!("{} {}", sip(&7u64), sip(&"abc"));
    println!("{}", sip(&P { id: 1, name: "x" }));
    let mut s = SipHasher::default();
    s.write(b"0123456789abcdef_tail");
    println!("{}", s.finish());
    let mut d = DefaultHasher::new();
    d.write(b"0123456789abcdef_tail");
    println!("{}", d.finish());
}
}

mod vec_lit_compare {
use std::hash::{Hash, Hasher};

struct FakeHasher<'a>(&'a mut Vec<u8>);
impl<'a> Hasher for FakeHasher<'a> {
    fn finish(&self) -> u64 {
        0
    }
    fn write(&mut self, bytes: &[u8]) {
        self.0.extend(bytes);
    }
}

fn fake_hash<A: Hash>(v: &mut Vec<u8>, a: A) {
    a.hash(&mut FakeHasher(v));
}

#[derive(Hash)]
enum E {
    A,
    B,
}

pub fn run() {
    let mut va = vec![];
    let mut vb = vec![];
    fake_hash(&mut va, E::A);
    fake_hash(&mut vb, E::B);
    println!("{:?} {:?} {}", va, vb, va != vb);
    let mut v = vec![];
    fake_hash(&mut v, 17u8);
    println!("{}", vec![17] == v);
    assert_eq!(vec![17], v);
}
}

fn main() {
    siphasher::run();
    vec_lit_compare::run();
}
