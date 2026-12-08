//@ edition: 2015
// Edition 2015 closures capture whole variables: a `move` closure that
// reads `x.0` moves `x`, and calling it as FnOnce drops `x` right away.
struct Noisy(&'static str);
impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn run_once(f: impl FnOnce() -> usize) -> usize {
    let r = f();
    println!("after call");
    r
}

fn run_generic<F: FnOnce() -> usize>(f: F) -> usize {
    let r = f();
    println!("after generic call");
    r
}

fn run_twice(f: impl Fn() -> usize) -> usize {
    let r = f() + f();
    println!("after fn calls");
    r
}

fn main() {
    let a = Noisy("a");
    println!("{}", run_once(move || a.0.len()));
    let b = Noisy("bb");
    println!("{}", run_generic(move || b.0.len()));
    let c = Noisy("ccc");
    println!("{}", run_twice(move || c.0.len()));
    let d = Noisy("d");
    let h: Box<dyn FnOnce()> = Box::new(move || println!("keep {}", d.0));
    h();
    println!("end");
}
