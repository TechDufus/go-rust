// #[track_caller] through trait objects: only the trait declaration's
// attribute carries the caller's location through a vtable.
use std::panic::Location;

trait Where {
    #[track_caller]
    fn declared(&self) -> u32 {
        Location::caller().line()
    }
    fn impl_only(&self) -> u32;
}

struct S;

impl Where for S {
    #[track_caller]
    fn impl_only(&self) -> u32 {
        Location::caller().line()
    }
}

fn main() {
    let d: &dyn Where = &S;
    let b: Box<dyn Where> = Box::new(S);
    println!("direct declared {}", S.declared());
    println!("direct impl_only {}", S.impl_only());
    println!("dyn declared {}", d.declared());
    println!("dyn impl_only {}", d.impl_only());
    println!("box impl_only {}", b.impl_only());
}
