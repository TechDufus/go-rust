// assert! / debug_assert! / assert_eq! / assert_ne! evaluate their operands
// (side effects included) and panic with exit 101 when they fail.
fn set(v: &mut Vec<u8>, x: u8) -> Result<(), u8> {
    v.push(x);
    if x > 5 { Err(x) } else { Ok(()) }
}

#[derive(Debug, PartialEq)]
struct P {
    a: u8,
    s: String,
}

fn main() {
    let mut v = Vec::new();
    assert!(set(&mut v, 1).is_ok(), "reentrant init");
    assert!(set(&mut v, 2).is_ok());
    debug_assert!(set(&mut v, 3).is_ok());
    assert_eq!(v.len(), 3);
    assert_ne!(v, vec![1u8]);
    assert_eq!(P { a: 1, s: "x".into() }, P { a: 1, s: "x".into() }, "structs {}", 1);
    let n: u64 = 7;
    assert_eq!(n, 7);
    println!("{:?}", v);
    let which = std::env::args().count();
    match which {
        1 => assert_eq!(P { a: 1, s: "x".into() }, P { a: 2, s: "y".into() }, "mismatch {} of {}", 1, 2),
        _ => unreachable!(),
    }
}
