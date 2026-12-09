use itertools::Itertools;

fn main() {
    let v = vec![3, 1, 4, 1, 5, 9, 2, 6];
    println!("{}", v.iter().join(", "));
    println!("{:?}", v.iter().sorted().dedup().collect_vec());
    println!("{:?}", v.iter().unique().collect::<Vec<_>>());
    println!("{:?}", v.iter().tuple_windows::<(_, _)>().map(|(a, b)| a + b).collect_vec());
    println!("{:?}", (1..4).cartesian_product('a'..'c').collect_vec());
    println!("{:?}", v.iter().minmax());
    println!("{:?}", v.chunks(3).map(|c| c.iter().sum::<i32>()).collect_vec());
    for (k, g) in &"aabbbc".chars().chunk_by(|c| *c) {
        print!("{}{} ", k, g.count());
    }
    println!();
    println!("{:?}", (1..=4).combinations(2).collect_vec());
    println!("{:?}", [1, 2, 3].iter().interleave([10, 20].iter()).collect_vec());
    println!("{:?}", v.iter().positions(|&x| x == 1).collect_vec());
    println!("{:?}", (0..5).fold_while(0, |acc, x| if acc > 3 { itertools::FoldWhile::Done(acc) } else { itertools::FoldWhile::Continue(acc + x) }).into_inner());
    let (even, odd): (Vec<i32>, Vec<i32>) = v.iter().partition_map(|&x| if x % 2 == 0 { itertools::Either::Left(x) } else { itertools::Either::Right(x) });
    println!("{:?} {:?}", even, odd);
}
