// `&Arc<dyn Tr>` in a parameter and a struct field is a reference to the
// refcounted handle: dropping the holder does not release the Arc.
use std::sync::Arc;

trait Aut {
    fn kind(&self) -> u8;
}
struct D(u8);
impl Aut for D {
    fn kind(&self) -> u8 {
        self.0
    }
}

struct Holder<'a> {
    a: &'a Arc<dyn Aut>,
}

fn f(a: &Arc<dyn Aut>) -> u8 {
    a.kind() + Arc::strong_count(a) as u8
}

fn hold(a: &Arc<dyn Aut>) -> Holder<'_> {
    Holder { a }
}

fn main() {
    let a: Arc<dyn Aut> = Arc::new(D(5));
    for _ in 0..3 {
        println!("{}", f(&a));
        let h = hold(&a);
        println!("{} {}", h.a.kind(), Arc::strong_count(h.a));
    }
    let b = a.clone();
    println!("{} {}", Arc::strong_count(&a), b.kind());
}
