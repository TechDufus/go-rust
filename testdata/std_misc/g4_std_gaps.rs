// Std APIs the G4 crates (rayon, toml, chrono, regex, crossbeam, tokio)
// use: Iterator::product, f64::copysign, [u8]::eq_ignore_ascii_case,
// Result::and_then, panic::catch_unwind on a non-panicking closure, and
// thread_local! statics (one copy per thread; with / with_borrow /
// with_borrow_mut / get / set / take / replace).

#[allow(unused_imports, dead_code)]
mod methods {
    use std::cell::{Cell, RefCell};
    use std::thread;

    thread_local! {
        static ID: Cell<usize> = Cell::new(7);
    }

    fn parse(s: &str) -> Result<Vec<i32>, String> {
        let r: Result<&str, String> = if s.is_empty() { Err("empty".into()) } else { Ok(s) };
        r.and_then(|s| s.split(',').map(|p| p.trim().parse::<i32>().map_err(|e| e.to_string())).collect())
    }

    pub fn run() {
        let p = (1..=5).product::<i32>();
        let q: u64 = (1..4u64).product();
        let f = |n: i32| (1..=n).product::<i32>();
        println!("{} {} {}", p, q, f(4));
        println!("{} {} {}", 3.5f64.copysign(-1.0), (-2.0f32).copysign(1.0), 0.0f64.copysign(-0.0).is_sign_negative());
        let mut buf = *b"JaN";
        let m: &mut [u8] = &mut buf;
        println!("{} {}", m.eq_ignore_ascii_case(b"jan"), "Feb".eq_ignore_ascii_case("FEB"));
        println!("{}", ID.with(|c| c.get()));
        ID.with(|c| c.set(c.get() + 1));
        println!("{}", ID.with(|c| c.get() * 2));
        println!("{:?} {:?} {:?}", parse("1, 2"), parse(""), parse("x"));
        let r = std::panic::catch_unwind(|| 40 + 2);
        println!("{:?}", r.is_ok());
        println!("{:?}", std::panic::catch_unwind(|| 5).ok());
    }
}

#[allow(unused_imports, dead_code)]
mod thread_locals {
    use std::cell::{Cell, RefCell};
    use std::thread;

    thread_local! {
        static COUNT: Cell<u32> = Cell::new(10);
        static LOG: RefCell<Vec<String>> = RefCell::new(Vec::new());
    }

    fn bump() -> u32 {
        COUNT.with(|c| {
            c.set(c.get() + 1);
            c.get()
        })
    }

    pub fn run() {
        bump();
        bump();
        println!("main {}", COUNT.get());
        let other = thread::spawn(|| {
            bump();
            COUNT.get()
        })
        .join()
        .unwrap();
        println!("thread {} main {}", other, COUNT.get());
        LOG.with_borrow_mut(|v| v.push("a".to_string()));
        LOG.with(|l| l.borrow_mut().push("b".to_string()));
        println!("{:?}", LOG.with_borrow(|v| v.join(",")));
        LOG.set(vec!["z".to_string()]);
        println!("{} {}", LOG.with_borrow(|v| v.len()), COUNT.replace(1));
        println!("{} {}", COUNT.take(), COUNT.get());
    }
}

fn main() {
    methods::run();
    thread_locals::run();
}
