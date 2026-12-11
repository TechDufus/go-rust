// mem::transmute takes its argument by value: the source (a boxed closure, a
// Drop value) is not dropped again (crossbeam-utils' scoped spawn).
use std::mem;

struct Noisy(&'static str);
impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    let a: Box<dyn FnOnce() + Send> = {
        let n = Noisy("captured");
        Box::new(move || println!("call {}", n.0))
    };
    let b: Box<dyn FnOnce() + Send + 'static> = unsafe { mem::transmute(a) };
    b();
    let c = Noisy("plain");
    let d: Noisy = unsafe { mem::transmute(c) };
    println!("moved {}", d.0);
}
