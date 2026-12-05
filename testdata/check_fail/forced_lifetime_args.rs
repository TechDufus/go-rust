//~ E0597
struct SomeStruct<T> {
    t: T,
}
struct Tup<T>(T);
enum SomeEnum<T> {
    SomeVariant(T),
}
fn take<T>(_x: T) {}
struct A;
impl A {
    fn method<T>(&self, _x: T) {}
}
fn outer<'a>(_p: &'a u32) {
    let c = 66;
    take::<&'a u32>(&c);
}
fn main() {
    let c = 66;
    SomeStruct::<&'static u32> { t: &c };
    Tup::<&'static u32>(&c);
    SomeEnum::SomeVariant::<&'static u32>(&c);
    take::<&'static u32>(&c);
    A.method::<&'static u32>(&c);
    take::<&u32>(&c);
    Tup::<&u32>(&c);
}
