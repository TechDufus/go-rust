// An untyped `let x = None;` takes its type from a later assignment through
// `*(&mut x)` / `*&mut x`, with tuple-struct constructors, tuples and struct
// literals typed syntactically.
#[derive(Debug)]
struct S(i32, String);

fn main() {
    let mut foo = None;
    *(&mut foo) = Some((S(0, "a".to_string()), 5u8));
    println!("{:?}", foo);
    let mut bar = None;
    if bar.is_none() {
        *&mut bar = Some(S(1, "b".into()));
    }
    println!("{:?}", bar);
}
