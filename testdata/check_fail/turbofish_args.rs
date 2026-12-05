//~ E0308
fn foo<T>(_x: T) {}
fn pair<A, B>(_a: A, _b: B) -> B {
    _b
}
fn lt<'a, T>(_x: &'a T) {}
fn gen<T: Default>() -> T {
    T::default()
}
fn main() {
    foo::<u32>('0'); // E0308
    foo::<u32>(5); // fine: literal
    foo::<_>('x'); // fine
    let _: u8 = pair::<i32, u8>(1, 2); // fine
    pair::<i32, u8>(1, "s"); // E0308
    lt::<String>(&5); // E0308
    let x: u16 = gen::<u32>(); // E0308
    let _ = x;
}
