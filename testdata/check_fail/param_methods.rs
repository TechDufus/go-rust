//~ E0599
trait Speak {
    fn speak(&self) -> u8;
}
trait Loud: Speak {
    fn loud(&self) -> u8 {
        self.speak()
    }
}
trait Ext {
    fn ext(&self) {}
}
impl<T> Ext for T {}
fn plain<T>(t: T) {
    t.speak();
    t.ext();
    let _: u8 = 1u8.into();
}
fn bounded<T: Speak>(t: T) {
    t.speak();
    t.loud();
    t.missing();
}
fn sup<T: Loud>(t: T) {
    t.speak();
    t.loud();
}
fn wher<T>(t: T)
where
    T: Speak,
{
    t.speak();
    t.nope();
}
fn std_bound<T: Clone>(t: T) {
    t.clone();
}
// fine: transitive supertraits and a method's where clause on an impl
// parameter
trait Deep: Loud {}
fn deep<T: Deep>(t: T) {
    t.speak();
}
struct H<L>(L);
impl<L> H<L> {
    fn call(self) -> u8
    where
        L: Speak,
    {
        self.0.speak()
    }
}
// fine: references implement Clone and ToOwned themselves
fn by_ref<T: Speak>(r: &T) {
    let _a = r.clone();
    let _b = r.to_owned();
}
fn main() {}
