use either::{for_both, Either, Left, Right};

fn parse(s: &str) -> Either<i32, String> {
    match s.parse() {
        Ok(n) => Left(n),
        Err(_) => Right(s.to_uppercase()),
    }
}

fn evens_or_all(even: bool) -> impl Iterator<Item = u32> {
    if even {
        Left((0..10).filter(|x| x % 2 == 0))
    } else {
        Right(0..4)
    }
}

fn main() {
    let a = parse("42");
    let b = parse("abc");
    println!("{:?} {:?}", a, b);
    println!("{} {} {} {}", a.is_left(), a.is_right(), b.is_left(), b.is_right());
    println!("{:?} {:?}", a.clone().left(), a.clone().right());
    println!("{:?}", a.clone().map_left(|n| n * 2));
    println!("{:?}", b.clone().map_right(|s| s.len()));
    println!("{}", a.clone().either(|n| n.to_string(), |s| s));
    println!("{}", for_both!(b.clone(), s => s.to_string().len()));
    println!("{:?}", a.as_ref().left());
    println!("{:?}", b.clone().flip());
    println!("{:?}", evens_or_all(true).collect::<Vec<_>>());
    println!("{:?}", evens_or_all(false).collect::<Vec<_>>());
    let all: Vec<Either<i32, String>> = vec![parse("1"), parse("x"), parse("3"), parse("y")];
    let (l, r): (Vec<i32>, Vec<String>) = all.iter().cloned().partition_map_either();
    println!("{:?} {:?}", l, r);
    let e: Either<i32, i32> = Right(5);
    println!("{}", e.into_inner());
    println!("{}", Left::<i32, i32>(1) < Right(0));
    println!("{}", a.unwrap_left());
    let s: Either<&str, &str> = Left("l");
    println!("{}", s);
    println!("{:?}", Either::<i32, i32>::Left(3).left_or(0) + Either::<i32, i32>::Right(4).left_or(10));
    let mut m: Either<Vec<i32>, ()> = Left(vec![1]);
    if let Left(v) = &mut m {
        v.push(2);
    }
    println!("{:?}", m);
}

trait PartitionMapEither {
    fn partition_map_either(self) -> (Vec<i32>, Vec<String>);
}

impl<I: Iterator<Item = Either<i32, String>>> PartitionMapEither for I {
    fn partition_map_either(self) -> (Vec<i32>, Vec<String>) {
        let mut l = Vec::new();
        let mut r = Vec::new();
        for e in self {
            match e {
                Left(x) => l.push(x),
                Right(x) => r.push(x),
            }
        }
        (l, r)
    }
}
