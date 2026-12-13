// std's From<&T> / From<&mut T> for NonNull<T> through `.into()` with the
// target fixed by a parameter (tokio's TimerEntry::init), thin and slice.
use std::ptr::NonNull;

struct Shared {
    n: u32,
}

struct Entry {
    inner: Shared,
}

fn reg(_d: u64, p: NonNull<Shared>) -> u32 {
    unsafe { p.as_ref().n }
}

fn reg_mut(p: NonNull<Shared>) {
    unsafe { (*p.as_ptr()).n += 1 };
}

fn main() {
    let mut e = Entry { inner: Shared { n: 7 } };
    println!("{}", reg(1, (&e.inner).into()));
    reg_mut((&mut e.inner).into());
    let p: NonNull<Shared> = NonNull::from(&e.inner);
    println!("{}", unsafe { p.as_ref().n });
    let v = [1u8, 2, 3];
    let s: NonNull<[u8]> = (&v[..]).into();
    println!("{}", s.len());
}
