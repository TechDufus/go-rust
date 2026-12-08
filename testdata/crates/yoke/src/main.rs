use std::borrow::Cow;
use yoke::{Yoke, Yokeable};

#[derive(Yokeable, Debug)]
struct Words<'a> {
    first: &'a str,
    rest: Cow<'a, str>,
}

fn main() {
    let y: Yoke<&'static str, Box<String>> = Yoke::<&'static str, Box<String>>::attach_to_cart(Box::new(String::from("hello world")), |s| &s[..5]);
    println!("{} {}", y.get(), y.backing_cart());
    let w: Yoke<Words<'static>, Box<String>> = Yoke::attach_to_cart(Box::new("alpha beta gamma".to_string()), |s| {
        let (a, b) = s.split_once(' ').unwrap();
        Words { first: a, rest: Cow::Borrowed(b) }
    });
    println!("{:?}", w.get());
    let m: Yoke<&'static str, Box<String>> = w.map_project(|w, _| w.first);
    println!("{}", m.get());
}
