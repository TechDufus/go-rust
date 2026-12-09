// Vec capacity follows std's RawVec: amortized max(2 * cap, needed,
// MIN_NON_ZERO_CAP) with the minimum 8 / 4 / 1 by element size, reserve vs
// reserve_exact, vec![..] literals exact, extend into with_capacity.
fn caps<T: Clone>(x: T, n: usize) -> Vec<usize> {
    let mut v = Vec::new();
    let mut out = vec![v.capacity()];
    for _ in 0..n {
        v.push(x.clone());
        if out.last() != Some(&v.capacity()) {
            out.push(v.capacity());
        }
    }
    out
}

fn main() {
    println!("{:?}", caps(1u8, 20));
    println!("{:?}", caps(1u32, 20));
    println!("{:?}", caps([0u8; 2000], 5));
    let mut v = vec![7u8, 8, 9];
    v.push(1);
    println!("{} {}", v.len(), v.capacity());
    let mut w: Vec<u64> = Vec::with_capacity(3);
    w.extend([1, 2, 3, 4]);
    println!("{}", w.capacity());
    let mut r: Vec<i32> = vec![1, 2];
    r.reserve(1);
    println!("{}", r.capacity());
    r.reserve(10);
    println!("{}", r.capacity());
    let mut x: Vec<i32> = vec![1, 2];
    x.reserve_exact(1);
    println!("{}", x.capacity());
}
