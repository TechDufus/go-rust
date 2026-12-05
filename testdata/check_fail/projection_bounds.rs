//~ E0277
trait Foo {
    const ID: usize;
    type Out;
}
struct S;
impl Foo for S {
    const ID: usize = 3;
    type Out = u8;
}
trait X<'a>
where
    for<'b> <Self as X<'b>>::U: Clone,
{
    type U: ?Sized;
}
impl X<'_> for i32 {
    type U = str;
}
impl X<'_> for u8 {
    type U = String;
}
const A: [i32; <i32 as Foo>::ID] = [0, 1, 2];
const B: [i32; <S as Foo>::ID] = [0, 1, 2];
fn f(_x: <u8 as Foo>::Out) {}
fn g(_x: <S as Foo>::Out) {}
impl S {
    fn h(&self) -> usize {
        <Self as Foo>::ID
    }
}
fn main() {
    let _ = <String as Foo>::ID;
}
struct Wrap<'a>(&'a u8);
trait Associate {
    type Associated;
}
trait Create {
    fn create() -> Self;
}
// fine: the where clause asserts the bound, as rustc trusts it
pub fn asserted<'a>()
where
    Wrap<'a>: Associate,
    <Wrap<'a> as Associate>::Associated: Create,
{
    <Wrap<'a> as Associate>::Associated::create();
}
