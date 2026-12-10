// A generic enum built in one branch with an unknown parameter
// (`Either::Left(0u8)`, R unknown) takes it from the other branch: if/else,
// match arms and an early `return` in a closure (itertools partition_map).
#[derive(Debug)]
enum Either<L, R> {
    Left(L),
    Right(R),
}

fn split<I: Iterator<Item = i32>, F: FnMut(i32) -> Either<i32, i32>>(it: I, mut f: F) -> (Vec<i32>, Vec<i32>) {
    let (mut a, mut b) = (Vec::new(), Vec::new());
    for x in it {
        match f(x) {
            Either::Left(l) => a.push(l),
            Either::Right(r) => b.push(r),
        }
    }
    (a, b)
}

fn main() {
    let (even, odd) = split(0..6, |x| if x % 2 == 0 { Either::Left(x) } else { Either::Right(x) });
    println!("{:?} {:?}", even, odd);
    let g = |s: &str| if s.is_empty() { Either::Left(0u8) } else { Either::Right(s.len()) };
    println!("{:?} {:?}", g(""), g("abc"));
    let h = |n: i32| match n {
        0 => Either::Left("zero"),
        1 => Either::Right(1.5f64),
        _ => Either::Left("many"),
    };
    println!("{:?} {:?} {:?}", h(0), h(1), h(7));
    let k = |n: u8| {
        if n > 3 {
            return Either::Right(vec![n]);
        }
        Either::Left(n)
    };
    println!("{:?} {:?}", k(1), k(9));
}
