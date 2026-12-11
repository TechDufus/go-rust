// mem::discriminant compares variants (payloads ignored); a non-enum value
// has a single discriminant.
#![allow(enum_intrinsics_non_enums)]
use std::mem;

#[allow(dead_code)]
enum Adt {
    First(u32, u32),
    Second(u64),
    Third,
}

fn main() {
    println!("{}", mem::discriminant(&Adt::First(0, 0)) == mem::discriminant(&Adt::First(1, 1)));
    println!("{}", mem::discriminant(&Adt::Second(5)) == mem::discriminant(&Adt::Third));
    println!("{}", mem::discriminant(&Some(1)) == mem::discriminant(&None::<i32>));
    println!("{}", mem::discriminant(&10) == mem::discriminant(&20));
    println!("{}", mem::discriminant(&"a") == mem::discriminant(&"b"));
}
