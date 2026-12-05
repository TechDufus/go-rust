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
// fine: methods of the wrapper itself (Box, Rc, Arc<Mutex<dyn ..>>)
fn wrappers() {
    use std::rc::Rc;
    use std::sync::{Arc, Mutex};
    let b: Box<dyn Foo> = Box::new(1isize);
    b.as_ref().bar();
    let mut b2: Box<dyn Foo> = Box::new(2isize);
    b2.as_mut().bar();
    let r: Rc<dyn Foo> = Rc::new(3isize);
    r.as_ref().bar();
    r.clone().bar();
    let _ = Rc::clone(&r);
    let a: Arc<Mutex<dyn Foo + Send>> = Arc::new(Mutex::new(4isize));
    a.lock().unwrap().bar();
    b.bar();
}
