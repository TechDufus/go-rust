//~ E0072
struct A { next: A }
enum List<T> { Cons(T, List<T>), Nil }
struct B { c: C }
struct C { b: Option<B> }
struct D(u8, (i32, [D; 2]));
struct W<T>(T);
struct E { w: W<E> }
struct Ok1 { next: Option<Box<Ok1>> }
struct Ok2 { v: Vec<Ok2>, r: Option<&'static Ok2> }
struct Ok3<T> { t: Option<Box<T>> }
struct Ok4 { o: Ok3<Ok4> }
struct P<T>(std::marker::PhantomData<T>);
struct Ok5 { p: P<Ok5> }
struct F { f: Result<u8, F> }
struct Sh<T, Sh> { t: T, s: Sh }
enum C0 { A }
enum C1 { A(C0, C0, C0) }
enum C2 { A(C1, C1, C1) }
fn main() {}
