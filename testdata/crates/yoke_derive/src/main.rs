use std::borrow::Cow;
use yoke::{Yoke, Yokeable};

#[derive(Yokeable, Debug, PartialEq)]
struct Words<'a> {
    first: &'a str,
    rest: Vec<&'a str>,
    count: usize,
}

#[derive(Yokeable, Debug)]
struct Owned<'a> {
    label: Cow<'a, str>,
    bytes: &'a [u8],
}

#[derive(Yokeable, Debug)]
enum Token<'a> {
    Word(&'a str),
    Num(u32),
    Eof,
}

#[derive(Yokeable)]
struct Wrapper<'a>(&'a str, u8);

fn parse(cart: &str) -> Words<'_> {
    let mut it = cart.split_whitespace();
    let first = it.next().unwrap_or("");
    let rest: Vec<&str> = it.collect();
    let count = rest.len() + 1;
    Words { first, rest, count }
}

fn main() {
    let y: Yoke<Words<'static>, String> = Yoke::attach_to_cart("alpha beta gamma delta".to_string(), |s| parse(s));
    println!("{:?}", y.get());
    println!("{} {}", y.get().first, y.get().rest.len());
    let y2: Yoke<Words<'static>, String> = y.map_project(|w, _| Words { first: w.rest[0], rest: vec![], count: 0 });
    println!("{:?}", y2.get());
    println!("{}", y2.backing_cart());

    let o: Yoke<Owned<'static>, Vec<u8>> = Yoke::attach_to_cart(b"hello world".to_vec(), |b| Owned {
        label: Cow::Borrowed(std::str::from_utf8(&b[..5]).unwrap()),
        bytes: &b[6..],
    });
    println!("{:?}", o.get());
    println!("{}", matches!(o.get().label, Cow::Borrowed(_)));
    let o2: Yoke<Owned<'static>, Vec<u8>> = o.map_project(|o, _| Owned { label: Cow::Owned(o.label.to_uppercase()), bytes: o.bytes });
    println!("{:?}", o2.get());

    let toks: Vec<Yoke<Token<'static>, Box<str>>> = ["word", "17", ""]
        .iter()
        .map(|s| {
            Yoke::attach_to_cart(s.to_string().into_boxed_str(), |s: &str| {
                if s.is_empty() {
                    Token::Eof
                } else if let Ok(n) = s.parse() {
                    Token::Num(n)
                } else {
                    Token::Word(s)
                }
            })
        })
        .collect();
    for t in &toks {
        println!("{:?}", t.get());
    }
    let w: Yoke<Wrapper<'static>, String> = Yoke::attach_to_cart("wrapped".to_string(), |s| Wrapper(s, 9));
    println!("{} {}", w.get().0, w.get().1);
    let st: Yoke<Wrapper<'static>, ()> = Yoke::new_always_owned(Wrapper("static", 1));
    println!("{}", st.get().0);
}
