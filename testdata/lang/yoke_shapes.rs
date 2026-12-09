// Shapes the yoke crate relies on: a trait's static fns through a blanket
// impl for `&'static T` (T = str), a closure typed by its `F: FnOnce(&<C as
// Deref>::Target) -> ..` bound with no turbofish, `Deref::deref` by name on
// a Box, and a MaybeUninit field read through as_ptr and dropped with
// drop_in_place.
use std::mem::MaybeUninit;
use std::ops::Deref;

trait Yokeable<'a>: 'static {
    type Output: 'a;
    fn make(from: Self::Output) -> Self;
    fn describe() -> &'static str;
}

impl<'a, T: 'static + ?Sized> Yokeable<'a> for &'static T {
    type Output = &'a T;
    fn make(from: &'a T) -> Self {
        unsafe { std::mem::transmute(from) }
    }
    fn describe() -> &'static str {
        "ref"
    }
}

impl<'a> Yokeable<'a> for u32 {
    type Output = u32;
    fn make(from: u32) -> Self {
        from + 1
    }
    fn describe() -> &'static str {
        "u32"
    }
}

struct Holder<Y: for<'a> Yokeable<'a>, C> {
    y: Y,
    cart: C,
}

impl<Y: for<'a> Yokeable<'a>, C: Deref> Holder<Y, C> {
    fn attach<F>(cart: C, f: F) -> Self
    where
        F: for<'de> FnOnce(&'de <C as Deref>::Target) -> <Y as Yokeable<'de>>::Output,
        <C as Deref>::Target: 'static,
    {
        let out = f(cart.deref());
        Holder { y: Y::make(out), cart }
    }
    fn kind() -> &'static str {
        Y::describe()
    }
}

struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

struct Slot<T> {
    slot: MaybeUninit<T>,
}

impl<T> Slot<T> {
    fn new(t: T) -> Self {
        Slot { slot: MaybeUninit::new(t) }
    }
    fn get(&self) -> &T {
        unsafe { &*self.slot.as_ptr() }
    }
}

impl<T> Drop for Slot<T> {
    fn drop(&mut self) {
        unsafe {
            self.slot.as_mut_ptr().drop_in_place();
        }
    }
}

fn main() {
    let h: Holder<&'static str, Box<String>> = Holder::attach(Box::new(String::from("hello world")), |s| {
        let (a, _) = s.split_once(' ').unwrap();
        a
    });
    println!("{} | {} | {}", h.y, h.cart, Holder::<&'static str, Box<String>>::kind());
    println!("{}", Holder::<u32, Box<u8>>::kind());

    let a = Slot::new(N("a"));
    let s = Slot::new("text");
    println!("{} {}", a.get().0, s.get());
    drop(a);
    println!("end");
}
