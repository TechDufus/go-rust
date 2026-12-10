// iter::repeat(x).take(n) / repeat_n clone x n times and drop it; vec![x; n]
// clones n-1 times and moves x in last (dropping it when n is 0). Clone and
// Drop are observable through a user impl; vec![String; n] owns distinct buffers.
use std::iter::{self, repeat};

struct D(u8);
impl Clone for D {
    fn clone(&self) -> D {
        println!("clone {}", self.0);
        D(self.0)
    }
}
impl Drop for D {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn repeat_char(c: char, count: usize) -> String {
    core::iter::repeat(c).take(count).collect()
}

fn main() {
    println!("[{}]", repeat_char('~', 5));
    println!("[{}]", repeat_char(' ', 0));
    let v: Vec<String> = iter::repeat(String::from("ab")).take(3).collect();
    println!("{:?}", v);
    let n: Vec<u32> = repeat(7u32).take(4).map(|x| x * 2).collect();
    println!("{:?}", n);
    for (i, s) in std::iter::repeat("x").take(2).enumerate() {
        println!("{} {}", i, s);
    }
    let total: i64 = repeat(3i64).take(5).sum();
    println!("{}", total);
    let ds: Vec<D> = repeat(D(9)).take(2).collect();
    println!("len {}", ds.len());
    let mut s = String::from("a");
    s.extend(repeat('b').take(3));
    println!("{}", s);
    let w = vec![D(1); 3];
    println!("w {}", w.len());
    let z: Vec<D> = vec![D(2); 0];
    println!("z {}", z.len());
    let e: Vec<D> = repeat(D(3)).take(0).collect();
    println!("e {}", e.len());
    let mut strs = vec![String::from("q"); 2];
    strs[0].push('!');
    println!("{:?}", strs);
    let rn: Vec<String> = iter::repeat_n(String::from("r"), 2).collect();
    println!("{:?}", rn);
}
