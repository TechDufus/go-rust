//~ E0308
fn test<T>(_a: T, _b: T) {}
fn pairv<T>(_a: Vec<T>, _b: T) {}
fn refs<T: ?Sized>(_a: &T, _b: &T) {}
fn main() {
    test(&mut 7, &7); // E0308
    test(&7, &mut 7); // fine: &mut coerces to &
    test(1, 2u8); // fine
    test(1, 2.0); // E0308
    test("a", String::new()); // E0308
    pairv(vec![1u8], 2); // fine
    pairv(vec![1u8], "x"); // E0308
    let v = vec![1, 2];
    refs(&v, &v); // fine
    test(Some(1), None); // fine
    test(|| 1, || 2); // E0308: distinct closure types
}
