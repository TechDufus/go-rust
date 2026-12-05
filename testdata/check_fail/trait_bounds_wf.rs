//~ E0277
trait Trait {}
trait Complete: Copy {}
struct MustBeCopy<T: Copy>(T);
struct Foo<T: Trait>(T);
enum Either<T> where T: Trait { L(T) }
impl Trait for u8 {}
fn require_copy<T: Copy>(_x: T) {}
fn require_trait<T: Trait>(_x: T) {}
impl<T> Foo<T> {
    fn new(_t: T) {}
}
impl<T> Complete for T {}
struct Holder<T> {
    a: MustBeCopy<T>,
    b: Either<T>,
    c: Foo<u8>,
    d: Foo<String>,
}
struct Ok1<T: Copy + Trait> {
    a: MustBeCopy<T>,
    b: Foo<T>,
}
fn g<T>(x: T, y: T) {
    require_copy(x);
    require_trait(y);
}
fn h<T: Copy>(x: T) -> MustBeCopy<T> {
    require_copy(x);
    MustBeCopy(x)
}
fn k<T>(_m: MustBeCopy<T>) {}
fn main() {}
