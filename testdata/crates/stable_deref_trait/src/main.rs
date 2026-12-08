use stable_deref_trait::{CloneStableDeref, StableDeref};
use std::rc::Rc;

fn addr<T: StableDeref>(t: &T) -> usize
where
    T::Target: Sized,
{
    let p: *const T::Target = &**t;
    p as usize
}

fn twice<T: CloneStableDeref<Target = str>>(t: T) -> String {
    let u = t.clone();
    format!("{}{}", &*t, &*u)
}

fn main() {
    let b = Box::new(5u32);
    let a1 = addr(&b);
    let moved = b;
    println!("{}", a1 == addr(&moved));
    println!("{}", twice(Rc::<str>::from("ab")));
    let v = vec![1, 2, 3];
    println!("{}", (&*v).len());
}
