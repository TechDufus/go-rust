// `Default::default()` passed for a param U fixed by `T: Convert<U>` and T's
// one impl; `From::from(x)` takes its target from the wanted type.
use std::error::Error;
use std::mem;

trait Convert<Target> {
    fn convert(&self) -> Target;
}
impl Convert<u32> for i16 {
    fn convert(&self) -> u32 {
        *self as u32
    }
}
impl Convert<i16> for u32 {
    fn convert(&self) -> i16 {
        *self as i16
    }
}

fn test<T: std::fmt::Debug, U: std::fmt::Debug>(t: T, u: U) -> String
where
    T: Convert<U>,
{
    format!("{:?}->{:?} {} {} {:?}", t, u, mem::size_of::<T>(), mem::size_of::<U>(), t.convert())
}

fn main() {
    println!("{}", test(22_i16, Default::default()));
    println!("{}", test(70000_u32, Default::default()));
    let e: Box<dyn Error> = From::from("boom");
    let f: Box<dyn Error + Send + Sync> = From::from(String::from("bang"));
    let s: String = From::from("text");
    let n: u64 = From::from(7u8);
    println!("{} {} {} {}", e, f, s, n);
}
