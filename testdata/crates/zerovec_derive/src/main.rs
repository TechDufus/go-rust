use std::borrow::Cow;
use zerovec::ule::{AsULE, ULE};
use zerovec::{VarZeroVec, ZeroMap, ZeroVec};

#[zerovec::make_ule(DateULE)]
#[derive(Copy, Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
#[zerovec::derive(Debug)]
struct Date {
    y: u64,
    m: u8,
    d: u8,
}

#[zerovec::make_ule(ColorULE)]
#[derive(Copy, Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
#[repr(u8)]
enum Color {
    Red = 1,
    Green = 2,
    Blue = 4,
}

#[zerovec::make_varule(PersonULE)]
#[derive(Clone, PartialEq, Eq, PartialOrd, Ord, Debug)]
#[zerovec::derive(Debug)]
struct Person<'a> {
    age: u8,
    name: Cow<'a, str>,
}

#[derive(ULE, Copy, Clone, Debug, PartialEq)]
#[repr(transparent)]
struct Level(u8);

fn main() {
    let dates = [Date { y: 2024, m: 2, d: 29 }, Date { y: 1999, m: 12, d: 31 }, Date { y: 1, m: 1, d: 1 }];
    let zv: ZeroVec<Date> = ZeroVec::alloc_from_slice(&dates);
    println!("{} {:?}", zv.len(), zv.get(1));
    println!("{}", zv.as_bytes().len());
    println!("{:?}", zv.iter().map(|d| d.y).collect::<Vec<_>>());
    println!("{:?}", zv.binary_search(&Date { y: 1, m: 1, d: 1 }).is_ok());
    let ule: DateULE = dates[0].to_unaligned();
    println!("{}", Date::from_unaligned(ule) == dates[0]);
    println!("{:?}", DateULE::validate_bytes(&[0u8; 5]).is_err());
    println!("{:?}", DateULE::validate_bytes(&[0u8; 10]).is_ok());

    let colors = ZeroVec::alloc_from_slice(&[Color::Blue, Color::Red, Color::Green]);
    println!("{:?} {:?}", colors.to_vec(), colors.as_bytes());
    println!("{:?}", ColorULE::validate_bytes(&[1, 2, 4]).is_ok());
    println!("{:?}", ColorULE::validate_bytes(&[3]).is_err());

    let people = vec![
        Person { age: 30, name: Cow::Borrowed("Alice") },
        Person { age: 25, name: Cow::Owned("Bob".to_string()) },
    ];
    let vzv: VarZeroVec<PersonULE> = VarZeroVec::from(&people);
    println!("{}", vzv.len());
    for p in vzv.iter() {
        println!("{:?}", p);
    }
    let first = vzv.get(0).unwrap();
    println!("{} {}", first.age, &first.name);

    let levels = [Level(1), Level(200)];
    let bytes = ULE::slice_as_bytes(&levels);
    println!("{:?} {:?}", bytes, Level::parse_bytes_to_slice(bytes).map(|l| l.len()));
    let mut m: ZeroMap<u32, Date> = ZeroMap::new();
    m.insert(&5, &Date { y: 5, m: 5, d: 5 });
    m.insert(&2, &Date { y: 2, m: 2, d: 2 });
    println!("{:?} {:?}", m.get(&2), m.get(&3));
}
