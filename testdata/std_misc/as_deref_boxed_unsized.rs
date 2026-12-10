// `as_deref` on Option<Box<str>> / Option<Box<[T]>> (regex-automata
// `c.name.as_deref()`): the boxed str / slice itself.
struct Capture {
    index: u32,
    name: Option<Box<str>>,
    sub: Box<u8>,
}

fn cap(index: u32, name: Option<&str>, sub: &u8) -> String {
    format!("{} {:?} {}", index, name, sub)
}

fn main() {
    let c = Capture { index: 3, name: Some("word".into()), sub: Box::new(7) };
    let d = Capture { index: 4, name: None, sub: Box::new(8) };
    for x in [&c, &d] {
        println!("{}", cap(x.index, x.name.as_deref(), &x.sub));
    }
    let v: Option<Box<[u8]>> = Some(vec![1, 2].into_boxed_slice());
    println!("{:?}", v.as_deref());
    let n: Option<Box<str>> = Some(String::from("hi").into_boxed_str());
    println!("{:?} {}", n.as_deref().map(str::len), n.as_deref().unwrap_or("-"));
}
