// Closures that consume captured values: by-move capture without `move`
// (the closure outlives the frame), FnOnce bodies that drop what they did not
// move out, and FnOnce callees consumed (dropped) right after the call.
struct Noisy(&'static str);
impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn consume(n: Noisy, x: i32) -> i32 {
    println!("consume {} {}", n.0, x);
    x * 2
}

// `logic` is moved into the returned closure (as syn's `meta::parser` does).
fn parser(logic: Noisy) -> Box<dyn FnOnce(i32) -> i32> {
    let pad = vec![0u64; 64];
    Box::new(move |x| consume(logic, x + pad.len() as i32))
}

fn build(tag: String) -> impl FnOnce() -> String {
    || finish(tag)
}

fn finish(t: String) -> String {
    format!("<{}>", t)
}

fn take(s: String) -> usize {
    s.len()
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
    let f = parser(Noisy("p"));
    let _spill = [7u8; 4096];
    println!("{}", f(1));

    let b = build("tag".to_string());
    let _spill2 = [9u8; 4096];
    println!("{}", b());

    let owned = String::from("owned");
    let g = || take(owned);
    println!("{}", g());

    let n = Noisy("borrowed");
    let peek = || n.0.len();
    println!("peek {}", peek());

    let a = Noisy("a");
    let once: Box<dyn FnOnce()> = Box::new(move || consume_unit(a));
    once();
    let k = Noisy("k");
    let keep: Box<dyn FnOnce()> = Box::new(move || println!("keep {}", k.0));
    keep();

    let x = Noisy("x");
    println!("{}", run_once(move || x.0.len()));
    let y = Noisy("yy");
    println!("{}", run_generic(move || y.0.len()));
    let z = Noisy("zzz");
    println!("{}", run_twice(move || z.0.len()));
    println!("end");
}

fn consume_unit(n: Noisy) {
    println!("consume {}", n.0);
}
