//~ E0599
struct NonClone;
#[derive(Clone)]
struct Foo<T> {
    x: T,
}
struct Object<T>(T);
impl<T: Eq> Object<T> {
    fn use_eq(&self) {}
}
impl<T> Object<T>
where
    T: Ord,
{
    fn use_ord(&self) {}
}
fn main() {
    let f = Foo { x: NonClone };
    let _ = f.clone();
    let o = Object(1.5f64);
    o.use_eq();
    o.use_ord();
    // fine
    let g = Foo { x: 1u8 };
    let _ = g.clone();
    let p = Object(1u8);
    p.use_eq();
    p.use_ord();
    let r = &f;
    let _ = r.clone();
    let _ = &f.x;
}
