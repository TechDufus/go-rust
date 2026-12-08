use tinystr::{tinystr, TinyAsciiStr};

fn main() {
    let s: TinyAsciiStr<8> = "Hello".parse().unwrap();
    println!("{} {} {} {}", s, s.len(), s.to_ascii_uppercase(), s.to_ascii_lowercase());
    println!("{} {}", s.is_ascii_alphabetic(), tinystr!(4, "ab12").is_ascii_alphanumeric());
    println!("{:?}", "toolongstring".parse::<TinyAsciiStr<4>>().is_err());
    println!("{:?}", "héllo".parse::<TinyAsciiStr<8>>().is_err());
    let t: TinyAsciiStr<4> = tinystr!(4, "us");
    println!("{} {}", t, t.to_ascii_titlecase());
}
