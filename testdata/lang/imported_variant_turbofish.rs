// Turbofish on an imported tuple variant (`Left::<i32, u8>(1)`) types the
// enum instance; comparisons between differently-written arms agree.
#[derive(Debug, PartialEq, Eq, PartialOrd, Ord, Clone, Copy)]
enum Either<L, R> {
    Left(L),
    Right(R),
}
use Either::{Left, Right};

fn main() {
    println!("{}", Left::<i32, i32>(1) < Right(0));
    println!("{}", Right::<u8, i32>(-1) > Left(9));
    let a: Either<i32, &str> = Right("x");
    println!("{}", a == Right("x"));
    println!("{:?}", Left::<i32, i32>(3).max(Right(1)));
}
