// mem::discriminant compares enum variants (payloads ignored), for user
// enums, Option and Result, in consts and generic code.
use std::mem::{self, discriminant, Discriminant};

enum Test {
    A(u8),
    B,
    C { a: u8, b: u8 },
}

const TEST_A: Discriminant<Test> = discriminant(&Test::A(5));

fn same<T>(a: &T, b: &T) -> bool {
    mem::discriminant(a) == mem::discriminant(b)
}

fn main() {
    let c = Test::C { a: 1, b: 2 };
    println!("{}", TEST_A == discriminant(&Test::A(17)));
    println!("{}", TEST_A == discriminant(&Test::B));
    println!("{}", discriminant(&c) == mem::discriminant(&Test::C { a: 9, b: 9 }));
    println!("{} {}", same(&Some(1), &Some(2)), same(&Some(1), &None));
    let ds: Vec<Discriminant<Test>> = vec![discriminant(&Test::B), discriminant(&c)];
    println!("{}", ds[0] != ds[1]);
}
