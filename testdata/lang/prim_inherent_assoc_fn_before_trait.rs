// `i32::from_str_radix(..)` / `<i32>::from_str_radix` with a user trait
// declaring the same associated fn for i32 (num-traits' Num): the
// primitive's inherent fn; `<i32 as Num>::` the trait's.
trait Num: Sized {
    fn from_str_radix(s: &str, r: u32) -> Result<Self, String>;
}
impl Num for i32 {
    fn from_str_radix(s: &str, r: u32) -> Result<i32, String> {
        <i32>::from_str_radix(s, r).map_err(|e| e.to_string())
    }
}
impl Num for f32 {
    fn from_str_radix(s: &str, _r: u32) -> Result<f32, String> {
        s.parse::<f32>().map_err(|e| e.to_string())
    }
}

fn main() {
    println!("{:?} {:?}", i32::from_str_radix("-ff", 16), <i32 as Num>::from_str_radix("zz", 10));
    println!("{:?} {:?}", <f32 as Num>::from_str_radix("1.5", 10), u8::from_str_radix("300", 10).is_err());
}
