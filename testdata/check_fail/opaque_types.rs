// The `impl Trait` result of a function is its own opaque type: it is not
// the hidden type, nor any other concrete type.
fn produce() -> impl Fn() -> i32 {
    || 1
}
fn numbers() -> impl Iterator<Item = u8> {
    vec![1u8, 2].into_iter()
}
fn errors() {
    let _x: i32 = produce();
    let _v: Vec<u8> = numbers();
}
// fine: calling, iterating, generic arguments, the same opaque type twice,
// and the defining function using its own result
fn take<T>(_: T) {}
fn count(it: impl Iterator<Item = u8>) -> usize {
    it.count()
}
fn rec(b: bool) -> impl Copy {
    if b {
        return (5, 6);
    }
    let x: (_, _) = rec(true);
    let _ = x;
    (1u32, 2u32)
}
fn main() {
    errors();
    let f = produce();
    let _: i32 = f();
    let _: i32 = produce()();
    for n in numbers() {
        let _: u8 = n;
    }
    let _: Vec<u8> = numbers().collect();
    take(produce());
    let _ = count(numbers());
    let pair = [produce(), produce()];
    let _ = pair[0]();
    let _ = rec(false);
}
// The first returned value fixes the hidden type; later ones must match it.
struct A;
struct B;
trait Tr {}
impl Tr for A {}
impl Tr for B {}
fn two(c: bool) -> impl Tr {
    if c {
        return A;
    }
    B
}
// fine
fn same(c: bool) -> impl std::fmt::Debug {
    if c {
        return 1;
    }
    2u64
}
fn iter(v: &[u8]) -> impl Iterator<Item = &u8> + '_ {
    if v.is_empty() {
        return v.iter();
    }
    v.iter()
}
fn diverges() -> impl std::fmt::Debug {
    if true {
        return "x";
    }
    panic!()
}
