// Provided methods of a generic trait run with the trait arguments of the
// impl they are called through: by method call, qualified path, or through
// a trait object (`dyn Bar<bool>` picks `impl Bar<bool>`).
trait Bar<T: Default + ToString> {
    fn bar(&self) -> String {
        T::default().to_string()
    }
}
struct S2;
impl Bar<i32> for S2 {}
impl Bar<bool> for S2 {}
struct S1;
impl Bar<u8> for S1 {}

// An impl for an object type written as a projection is never selected:
// the object's built-in candidate wins.
trait Mirror {
    type Assoc: ?Sized;
}
impl<T: ?Sized> Mirror for T {
    type Assoc = T;
}
trait Q: 'static {
    fn q(&self);
}
impl Q for i32 {
    fn q(&self) {
        println!("i32");
    }
}
impl Q for <dyn Q as Mirror>::Assoc where Self: 'static {
    fn q(&self) {
        println!("dyn Q");
    }
}
fn foo<T: Q + ?Sized>(t: &T) {
    t.q();
}

fn main() {
    let s1 = S1;
    println!("{}", s1.bar());
    let s2 = S2;
    println!("{}", <S2 as Bar<bool>>::bar(&s2));
    println!("{}", <S2 as Bar<i32>>::bar(&s2));
    let d: &dyn Bar<bool> = &s2;
    println!("{}", Bar::<bool>::bar(&s2));
    println!("{}", d.bar());
    let d: &dyn Bar<i32> = &s2;
    println!("{}", d.bar());
    foo(&1 as &dyn Q);
}
