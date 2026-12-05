//~ E0277 E0308
// Iterator chains are typed: sum/product of the wrong item type, and an
// iterator where another type is expected.
use std::collections::HashMap;
use std::iter::Peekable;
use std::slice::Iter;
use std::str::Chars;
// fine: concrete iterator types named in signatures, fields and lets
struct P<'a> { c: Peekable<Chars<'a>> }
fn it(v: &[u8]) -> Iter<'_, u8> { v.iter() }
fn chars(s: &str) -> Chars<'_> { s.chars() }
fn main() {
    let _ = vec![(), ()].iter().sum::<i32>();
    let _ = vec![(), ()].iter().product::<i32>();
    let _ = Some(()).iter().map(|()| 1).sum::<f32>();
    let _: u8 = [1u16, 2].iter().sum();
    let _: u8 = vec![(), ()].iter();
    let _: u8 = vec![0, 1].iter().map(|x| { x; });
    // fine: matching sums, references to numbers, adapters, loops
    let _ = vec![1, 2].iter().sum::<i32>();
    let _: f64 = [1.0, 2.0].iter().map(|x| x * 2.0).sum();
    let _ = (0..10).map(|i| i * 2).sum::<u64>();
    let _ = [1u8, 2].iter().copied().product::<u8>();
    let words = "a bb ccc";
    let _: usize = words.split_whitespace().map(|w| w.len()).sum();
    let mut m = HashMap::new();
    m.insert("k", 1u32);
    let _: u32 = m.values().sum();
    for (i, c) in words.chars().enumerate() {
        let _: usize = i;
        let _: char = c;
    }
    for i in 0..3usize {
        let _: usize = i;
    }
    let v = vec![3, 1, 2];
    let _ = v.iter().filter(|x| **x > 1).count();
    let _ = v.iter().fold(0, |acc, x| acc + x);
    let _: Option<&i32> = v.iter().max_by_key(|x| **x);
    let mut p = P { c: "xy".chars().peekable() };
    let _ = p.c.peek();
    let _: Iter<'_, u8> = it(&[1]);
    let _ = chars("a");
}
