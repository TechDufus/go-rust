// E0275 in function bodies: inductive blanket-impl cycles, plus valid look-alike.
#![allow(dead_code)]

trait Magic: Copy {}
impl<T: Magic> Magic for T {}
struct NoMagic;
fn need_magic<T: Magic>(_x: T) {}

trait Dum {}
trait Dee {}
impl<T: Dum> Dee for T {}
impl<T: Dee> Dum for T {}
fn need_dum<T: Dum>(_x: T) {}

fn f1() {
    need_magic(NoMagic);
}

fn f2() {
    need_dum(42i32);
}

fn main() {
    // Valid look-alike: Box<dyn Debug> can box itself without infinite type.
    let mut b: Box<dyn std::fmt::Debug> = Box::new(1);
    b = Box::new(b);
    let _ = b;
}
