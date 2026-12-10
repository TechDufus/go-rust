// fn-local renamed imports of std functions (`use core::mem::size_of as s;
// s::<T>()`, `use std::cmp::max as biggest`) call the original function.
struct G {
    a: Vec<(u32, u32)>,
    extra: usize,
}

impl G {
    fn memory_usage(&self) -> usize {
        use core::mem::size_of as s;
        s::<G>() + self.a.len() * s::<(u32, u32)>() + self.extra
    }
}

fn main() {
    use std::cmp::max as biggest;
    use std::mem::{replace as swap_in, take};
    let g = G { a: vec![(1, 2), (3, 4)], extra: 5 };
    println!("{}", g.memory_usage());
    println!("{}", biggest(3, 9));
    let mut v = vec![1, 2];
    let old = swap_in(&mut v, vec![7]);
    let t = take(&mut v);
    println!("{:?} {:?} {:?}", old, t, v);
}
