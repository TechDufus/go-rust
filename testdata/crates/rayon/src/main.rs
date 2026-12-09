use rayon::prelude::*;

fn main() {
    let v: Vec<u64> = (1..=1000).collect();
    let s: u64 = v.par_iter().map(|x| x * x).sum();
    println!("{}", s);
    let evens: Vec<u64> = v.par_iter().filter(|x| *x % 100 == 0).cloned().collect();
    println!("{:?}", evens);
    let mut w = vec![5, 3, 9, 1, 7];
    w.par_sort();
    println!("{:?}", w);
    let (a, b) = rayon::join(|| (1..=10).sum::<i32>(), || (1..=5).product::<i32>());
    println!("{} {}", a, b);
    let m = v.par_iter().max().unwrap();
    println!("{} {}", m, v.par_iter().any(|x| *x == 777));
    let strs: Vec<String> = (0..4).into_par_iter().map(|i| format!("s{}", i)).collect();
    println!("{:?}", strs);
}
