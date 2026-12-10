// Tuple-struct and tuple-variant constructors as values: bound to a local,
// typed as fn pointers, passed to generic Fn bounds and to map(), for
// generic types, and std Some / Ok / Err where a fn pointer is wanted.
#[derive(PartialEq, Debug, Clone)]
struct Foo(isize);
#[derive(PartialEq, Debug)]
struct Bar(isize, isize);
#[derive(Debug)]
struct Wrap<T>(T);
#[derive(Debug)]
enum E {
    One(u8),
    Two(u8, String),
    Nil,
}
#[derive(Debug)]
enum G<T> {
    V(T),
}

fn apply<F: Fn(isize) -> Foo>(f: F, x: isize) -> Foo {
    f(x)
}

fn main() {
    let f = Foo;
    println!("{:?}", f(1));
    let g: fn(isize, isize) -> Bar = Bar;
    println!("{:?}", g(4, 7));
    println!("{:?}", apply(Foo, 9));
    let w: fn(u8) -> Wrap<u8> = Wrap;
    println!("{:?}", w(3));
    let one = E::One;
    let two = E::Two;
    println!("{:?} {:?} {:?}", one(1), two(2, "x".to_string()), E::Nil);
    let v: Vec<Foo> = vec![1, 2, 3].into_iter().map(Foo).collect();
    println!("{:?}", v);
    let e: Vec<E> = vec![5u8, 6].into_iter().map(E::One).collect();
    println!("{:?}", e);
    let gv: fn(i64) -> G<i64> = G::V;
    println!("{:?}", gv(-4));
    let ws: Vec<Wrap<&str>> = ["a", "b"].iter().copied().map(Wrap).collect();
    println!("{:?}", ws);
    println!("{:?}", via(Some));
    let ok: fn(i32) -> Result<i32, String> = Ok;
    let err: fn(String) -> Result<i32, String> = Err;
    println!("{:?} {:?}", ok(1), err("bad".to_string()));
}

fn via(x: fn(u32) -> Option<u32>) -> (Option<u32>, Option<u32>) {
    (x(1), x(2))
}
