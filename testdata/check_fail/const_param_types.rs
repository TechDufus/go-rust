#![allow(unused)]
struct Foo<const N: [u8; 0]>;
struct Bar<const N: ()>;
struct No;
struct Fez<const N: No>;
struct Faz<const N: &'static u8>;
struct Fiz<const N: !>;
enum Goo<const N: ()> { A, B }
union Boo<const N: ()> { a: () }
fn f<const N: &'static str>() {}
struct Ok1<const N: usize, const B: bool, const C: char, const I: i128>;
fn main() {}
