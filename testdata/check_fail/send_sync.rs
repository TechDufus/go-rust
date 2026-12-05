//~ E0277
use std::cell::{Cell, RefCell};
use std::marker::PhantomData;
use std::rc::Rc;
use std::sync::{Arc, Mutex};
fn is_send<T: Send>(_: T) {}
fn is_sync<T: Sync>() {}
struct Plain(u8, String);
struct HasRc { r: Rc<u8> }
struct Ph<T>(PhantomData<T>);
struct Unsafe(*const u8);
unsafe impl Send for Unsafe {}
trait Foo: Send {}
impl Foo for Rc<i8> {}
impl Foo for Plain {}
static BAD: RefCell<u8> = RefCell::new(0);
static GOOD: Mutex<u8> = Mutex::new(0);
fn main() {
    is_send(1u8);
    is_send(Plain(1, String::new()));
    is_send(Rc::new(1));
    is_send(HasRc { r: Rc::new(1) });
    is_send(Unsafe(std::ptr::null()));
    is_send(Arc::new(Cell::new(1)));
    is_send(Arc::new(Mutex::new(Cell::new(1))));
    is_send(&Cell::new(1));
    is_send(&mut Cell::new(1));
    is_sync::<Cell<u8>>();
    is_sync::<Mutex<Cell<u8>>>();
    is_sync::<Plain>();
    is_sync::<*const u8>();
    is_send(Box::new(Rc::new(1)));
    is_send(vec![Rc::new(1)]);
}
