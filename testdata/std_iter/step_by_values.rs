// Iterator::step_by on range values (also reversed) and on a range whose
// start is inferred usize from a later `start..v.len()`.
fn sum_pairs(v: &[u32]) -> (u32, usize) {
    let mut start = 0;
    if v.len() & 1 != 0 {
        start += 1;
    }
    let mut s = 0;
    let mut n = 0;
    for i in (start..v.len()).step_by(2) {
        s += v[i];
        n = i;
    }
    (s, n)
}

fn main() {
    println!("{:?} {:?}", sum_pairs(&[1, 2, 3, 4, 5]), sum_pairs(&[1, 2, 3, 4]));
    let evens: Vec<i32> = (0..10).step_by(3).collect();
    println!("{:?}", evens);
    for x in (1..=7).rev().step_by(2) {
        print!("{} ", x);
    }
    println!();
    let mut k = 0u64;
    for _ in (0..100u64).step_by(7) {
        k += 1;
    }
    println!("{}", k);
}
