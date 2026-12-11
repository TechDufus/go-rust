use std::borrow::Cow;
use zerofrom::ZeroFrom;

#[derive(ZeroFrom, Debug)]
struct Person<'a> {
    name: Cow<'a, str>,
    #[zerofrom(clone)]
    tags: Vec<String>,
    age: u8,
}

#[derive(ZeroFrom, Debug)]
struct Borrowed<'zf> {
    s: &'zf str,
    b: &'zf [u8],
}

#[derive(ZeroFrom, Debug)]
enum Choice<'a> {
    Text(Cow<'a, str>),
    Pair(&'a str, u32),
    Named { value: &'a [u16] },
    Nothing,
}

fn main() {
    let owned = Person { name: Cow::Owned("Ada".to_string()), tags: vec!["x".to_string(), "y".to_string()], age: 36 };
    let z = Person::zero_from(&owned);
    println!("{:?}", z);
    println!("{}", matches!(z.name, Cow::Borrowed(_)));
    println!("{:?}", z.tags);

    let b = Borrowed { s: "text", b: &[1, 2, 3] };
    let zb = Borrowed::zero_from(&b);
    println!("{:?}", zb);

    let cs = [
        Choice::Text(Cow::Owned("own".into())),
        Choice::Pair("p", 2),
        Choice::Named { value: &[1, 2] },
        Choice::Nothing,
    ];
    for c in &cs {
        let z = Choice::zero_from(c);
        println!("{:?}", z);
    }
    let owned_string = "abc".to_string();
    let s: &str = <&str as ZeroFrom<String>>::zero_from(&owned_string);
    println!("{}", s);
    let c: Cow<str> = Cow::zero_from("lit");
    println!("{:?}", c);
    let o: Option<&str> = Option::<&str>::zero_from(&Some("o"));
    println!("{:?}", o);
}
