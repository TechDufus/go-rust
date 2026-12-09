// An unsuffixed literal passed (directly, by reference, or through a `let`)
// for a generic parameter takes the one numeric type implementing its bound,
// including through a blanket `impl<T: Foo> Quux for T`; a `#[derive(Copy,
// Clone)]` type clones bitwise; a struct literal's `..base` temporary drops
// the fields the literal overrides; a dropping const read as a place
// (`BAR.0`, `A::BAZ.0`) is a temporary dropped at the end of the statement.
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};

trait CompareTo<T> {
    fn same_as(&self, t: T) -> bool;
}
impl CompareTo<i64> for i64 {
    fn same_as(&self, t: i64) -> bool {
        *self == t
    }
}
fn with_trait<C: CompareTo<i64>>(c: &C) -> bool {
    c.same_as(22)
}

pub trait Foo {
    type A;
    fn boo(&self) -> <Self as Foo>::A;
}
impl Foo for isize {
    type A = usize;
    fn boo(&self) -> usize {
        42
    }
}
fn foo2<I: Foo>(x: I) -> <I as Foo>::A {
    x.boo()
}

mod traits {
    pub trait Get {
        fn f(&self) -> isize;
    }
    impl Get for isize {
        fn f(&self) -> isize {
            10 + *self
        }
    }
}
trait Quux: traits::Get {}
impl<T: traits::Get> Quux for T {}
fn via_blanket<T: Quux>(x: &T) -> isize {
    x.f()
}

static CLONED: AtomicBool = AtomicBool::new(false);
#[derive(Copy)]
struct Liar;
impl Clone for Liar {
    fn clone(&self) -> Self {
        CLONED.store(true, Ordering::SeqCst);
        *self
    }
}
#[derive(Copy, Clone)]
struct Innocent(#[allow(dead_code)] Liar);

static DROPS: AtomicUsize = AtomicUsize::new(0);
struct D(usize);
impl Drop for D {
    fn drop(&mut self) {
        DROPS.fetch_add(self.0, Ordering::SeqCst);
    }
}
struct Pair {
    a: D,
    _b: isize,
}
const BAR: D = D(100);
impl D {
    const BAZ: D = D(1000);
}

fn main() {
    println!("{} {}", 22_i64.same_as(22), with_trait(&22));
    let a = 42;
    println!("{}", foo2(a));
    println!("{}", via_blanket(&5));

    let _ = Innocent(Liar).clone();
    println!("cloned: {}", CLONED.load(Ordering::SeqCst));
    let _ = Liar.clone();
    println!("cloned: {}", CLONED.load(Ordering::SeqCst));

    {
        let _p = Pair {
            a: D(1),
            ..Pair { a: D(10), _b: 2 }
        };
        println!("drops {}", DROPS.load(Ordering::SeqCst));
    }
    println!("drops {}", DROPS.load(Ordering::SeqCst));
    println!("{}", BAR.0);
    println!("drops {}", DROPS.load(Ordering::SeqCst));
    println!("{}", D::BAZ.0);
    println!("drops {}", DROPS.load(Ordering::SeqCst));
}
