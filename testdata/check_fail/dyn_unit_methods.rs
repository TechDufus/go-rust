//~ E0599
// Methods no trait of a trait object (or its supertraits) declares, and
// methods `()` does not have.
trait Foo { fn bar(&self) {} }
impl Foo for isize {}
trait Bar: Foo { fn baz(&self) {} }
trait Owned { fn owned(self: Box<Self>); }
fn main() {
    let _ = ().foo();
    (&5isize as &dyn Foo).foo();
    let b: &dyn Bar = todo!();
    b.qux();
    // fine
    (&5isize as &dyn Foo).bar();
    b.bar();
    b.baz();
    let _ = ().clone();
    let _ = 0u8.to_string();
}
