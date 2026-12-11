// A closure parameter written as a struct pattern through an alias
// (`|Bar { x }|` with `type Bar = Foo<u32>`) is typed by the alias; a
// block-local generic struct literal takes its arguments from the wanted
// type or from its fields.
struct Pt<T> {
    x: T,
    y: T,
}
type P32 = Pt<u32>;

fn main() {
    struct Foo<T> {
        x: T,
    }
    type Bar = Foo<u32>;
    let spam = |Bar { x }| x != 0;
    println!("{} {}", spam(Foo { x: 10 }), spam(Foo { x: 0 }));
    let f = |P32 { x, y }: P32| x * 10 + y;
    println!("{}", f(Pt { x: 4, y: 2 }));
    let P32 { x, .. } = Pt { x: 7, y: 8 };
    match (Pt { x: 1u32, y: 9 }) {
        P32 { x: 1, y } => println!("{} {}", x, y),
        _ => println!("no"),
    }
    struct W<T> {
        v: T,
    }
    let w = W { v: 3u8 };
    let s = W { v: "s" };
    let big = W { v: u64::MAX };
    println!("{} {} {} {}", w.v.wrapping_add(255), s.v, big.v, std::mem::size_of_val(&w));
}
