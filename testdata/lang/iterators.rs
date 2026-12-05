struct Fib {
    a: u64,
    b: u64,
}

impl Iterator for Fib {
    type Item = u64;
    fn next(&mut self) -> Option<u64> {
        let r = self.a;
        self.a = self.b;
        self.b += r;
        Some(r)
    }
}

fn main() {
    let v: Vec<u64> = Fib { a: 0, b: 1 }.take(10).collect();
    println!("{:?}", v);
    let s: u64 = Fib { a: 0, b: 1 }.take_while(|&x| x < 100).filter(|x| x % 2 == 0).sum();
    println!("{}", s);
    let names = vec!["ann", "bob", "cy"];
    let ages = vec![30, 25, 41];
    let pairs: Vec<(&str, i32)> = names.iter().cloned().zip(ages.iter().cloned()).collect();
    println!("{:?}", pairs);
    let oldest = pairs.iter().max_by_key(|(_, a)| *a).unwrap();
    println!("{:?}", oldest);
    let (young, old): (Vec<&i32>, Vec<&i32>) = ages.iter().partition(|&&a| a < 30);
    println!("{:?} {:?}", young, old);
    let flat: Vec<i32> = vec![vec![1, 2], vec![], vec![3]].into_iter().flatten().collect();
    println!("{:?}", flat);
    let fm: Vec<char> = names.iter().flat_map(|n| n.chars().take(1)).collect();
    println!("{:?}", fm);
    let pos = ages.iter().position(|&a| a == 25);
    println!("{:?}", pos);
    println!("{}", ages.iter().any(|&a| a > 40));
    println!("{}", ages.iter().all(|&a| a > 20));
    let folded = (1..=5).fold(String::new(), |acc, x| format!("{}{}", acc, x));
    println!("{}", folded);
    let mut it = [1, 2, 3].iter().peekable();
    while let Some(x) = it.next() {
        if let Some(&&nx) = it.peek() {
            print!("{}->{} ", x, nx);
        }
    }
    println!();
    let chunks: Vec<Vec<i32>> = (1..=7).collect::<Vec<_>>().chunks(3).map(|c| c.to_vec()).collect();
    println!("{:?}", chunks);
    let w: Vec<i32> = [1, 2, 3, 4].windows(2).map(|w| w[0] * w[1]).collect();
    println!("{:?}", w);
    let mut sorted = vec!["pear", "fig", "banana", "kiwi"];
    sorted.sort_by(|a, b| a.len().cmp(&b.len()).then(a.cmp(b)));
    println!("{:?}", sorted);
    sorted.sort_by_key(|s| std::cmp::Reverse(s.len()));
    println!("{:?}", sorted);
    let total: f64 = [1.5, 2.5].iter().sum();
    println!("{}", total);
    let prod: u64 = (1..=10).product();
    println!("{}", prod);
    let mx = [3.5, 1.2, 9.9].iter().cloned().fold(f64::MIN, f64::max);
    println!("{}", mx);
    let c = "a-b-c".split('-').rev().collect::<Vec<_>>().join("+");
    println!("{}", c);
    let scan: Vec<i32> = [1, 2, 3, 4].iter().scan(0, |acc, &x| { *acc += x; Some(*acc) }).collect();
    println!("{:?}", scan);
    let last = (1..4).map(|x| x * x).last();
    println!("{:?}", last);
    let nums = vec![4, 8, 15, 16, 23, 42];
    let evens = nums.iter().filter(|n| *n % 2 == 0).count();
    println!("{} {:?} {:?}", evens, nums.iter().min(), nums.iter().rev().skip(1).next());
    let dedup: Vec<i32> = { let mut d = vec![1, 1, 2, 3, 3, 3, 1]; d.dedup(); d };
    println!("{:?}", dedup);
    let strs: Vec<String> = nums.iter().map(|n| n.to_string()).collect();
    println!("{}", strs.join(","));
    let cyc: Vec<i32> = [1, 2].iter().cycle().take(5).cloned().collect();
    println!("{:?}", cyc);
    let mut e = (10..13).enumerate().rev();
    println!("{:?}", e.next());
    let sum_sq: i32 = (1..=3).map(|x| x * x).rev().sum();
    println!("{}", sum_sq);
    let found = nums.iter().find(|&&x| x > 15);
    println!("{:?}", found);
    let fmapped: Vec<i32> = ["1", "x", "3"].iter().filter_map(|s| s.parse().ok()).collect();
    println!("{:?}", fmapped);
}
