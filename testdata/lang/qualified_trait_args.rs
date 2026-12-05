trait T<const A: usize> {
    fn l() -> usize;
}
trait G<X> {
    fn name() -> &'static str;
}
struct S;
struct W;
impl<const N: usize> T<N> for S {
    fn l() -> usize {
        N * 2
    }
}
impl T<1> for W {
    fn l() -> usize {
        100
    }
}
impl T<2> for W {
    fn l() -> usize {
        200
    }
}
impl G<u8> for S {
    fn name() -> &'static str {
        "u8"
    }
}
impl G<i64> for S {
    fn name() -> &'static str {
        "i64"
    }
}
fn main() {
    println!("{} {}", <S as T<5>>::l(), <S as T<7>>::l());
    println!("{} {}", <W as T<1>>::l(), <W as T<2>>::l());
    println!("{} {}", <S as G<u8>>::name(), <S as G<i64>>::name());
}
