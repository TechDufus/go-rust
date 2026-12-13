// std::array::from_fn: one call per index in order (an FnMut closure
// mutating a capture), [T; N] from the binding, a field, or the turbofish,
// owned elements dropped with the array.
use std::array;
use std::collections::LinkedList;

#[derive(Debug, Default)]
struct Info {
    n: u32,
}

struct Sharded {
    shards: [Vec<usize>; 4],
}

struct D(u8);
impl Drop for D {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    let a: [usize; 5] = array::from_fn(|i| i * i);
    println!("{:?}", a);
    let s = Sharded { shards: std::array::from_fn(|i| vec![i; i]) };
    println!("{:?}", s.shards);
    let l: [LinkedList<u8>; 3] = array::from_fn(|_| LinkedList::default());
    println!("{:?}", l.iter().map(|x| x.len()).collect::<Vec<_>>());
    let inner = std::array::from_fn::<Info, 2, _>(|_| Info::default());
    println!("{:?}", inner);
    let mut k = 10;
    let b: [String; 3] = array::from_fn(|i| {
        k += 1;
        format!("{}-{}", i, k)
    });
    println!("{:?} {}", b, k);
    let d: [D; 2] = array::from_fn(|i| D(10 + i as u8));
    println!("{}", d[1].0);
}
