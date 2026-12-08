use std::borrow::Cow;
use zerofrom::ZeroFrom;

#[derive(ZeroFrom, Debug)]
struct Name<'a> {
    first: Cow<'a, str>,
    tag: &'a str,
    n: u32,
}

fn main() {
    let owned = Name { first: Cow::Owned("Ada".to_string()), tag: "x", n: 7 };
    let b: Name = Name::zero_from(&owned);
    println!("{:?} {}", b, matches!(b.first, Cow::Borrowed(_)));
    let owned_s = String::from("abc");
    let s: &str = <&str as ZeroFrom<String>>::zero_from(&owned_s);
    println!("{}", s);
}
