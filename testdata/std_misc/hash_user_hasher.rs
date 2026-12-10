// std's Hash impls into a user Hasher: the exact write_* calls (integers via
// their method, bool as u8, char as u32, str through write_str, sequences as a
// length prefix then one write of integer bytes), derived structs and enums.
use std::hash::{Hash, Hasher};

// Records every call so the stream std's Hash impls write is visible.
struct Rec {
    log: Vec<String>,
    h: u64,
}
impl Hasher for Rec {
    fn finish(&self) -> u64 {
        self.h
    }
    fn write(&mut self, bytes: &[u8]) {
        self.log.push(format!("w{:?}", bytes));
        for b in bytes {
            self.h = (self.h ^ *b as u64).wrapping_mul(0x100000001b3);
        }
    }
    fn write_u32(&mut self, i: u32) {
        self.log.push(format!("u32:{}", i));
        self.h = self.h.rotate_left(5) ^ i as u64;
    }
}

#[derive(Hash)]
struct P {
    a: u8,
    b: String,
    c: (i16, bool),
}

#[derive(Hash)]
enum E {
    A,
    B(u64),
}

#[derive(Hash)]
#[repr(u8)]
enum R {
    X = 3,
    Y = 9,
}

fn run<T: Hash + ?Sized>(v: &T) -> (u64, Vec<String>) {
    let mut r = Rec { log: Vec::new(), h: 0xcbf29ce484222325 };
    v.hash(&mut r);
    (r.finish(), r.log)
}

fn main() {
    println!("{:?}", run(&7u32));
    println!("{:?}", run(&-2i64));
    println!("{:?}", run(&'z'));
    println!("{:?}", run(&true));
    println!("{:?}", run(&"hi"));
    println!("{:?}", run(&vec![1u16, 2, 3]));
    println!("{:?}", run(&[true, false][..]));
    println!("{:?}", run(&Some(5u8)));
    println!("{:?}", run(&None::<u8>));
    println!("{:?}", run(&P { a: 1, b: "x".to_string(), c: (-1, true) }));
    println!("{:?}", run(&E::A));
    println!("{:?}", run(&E::B(4)));
    println!("{:?}", run(&R::Y));
    println!("{:?}", run(&(1u8, "ab", [2u32, 3])));
    let mut s = Rec { log: Vec::new(), h: 1 };
    let st: &mut Rec = &mut s;
    10u32.hash(st);
    "q".hash(st);
    println!("{} {:?}", s.finish(), s.log);
}
