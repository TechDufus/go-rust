use std::marker::PhantomData;
struct M<T>(PhantomData<T>);
impl<T> M<T> {
    fn name(&self) -> &'static str { std::any::type_name::<T>() }
}
fn main() {
    let ph: PhantomData<u8> = PhantomData;
    println!("{:?}", ph);
    let m: M<u16> = M(PhantomData);
    println!("{}", m.name());
}
