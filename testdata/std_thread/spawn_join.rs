use std::thread;
use std::time::Duration;

fn fib(n: u64) -> u64 {
    if n < 2 { n } else { fib(n - 1) + fib(n - 2) }
}

struct Noisy(&'static str);

impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    let h = thread::spawn(|| fib(15));
    println!("fib(15) = {}", h.join().unwrap());

    let data = vec![1, 2, 3];
    let h = thread::spawn(move || {
        let s: i32 = data.iter().sum();
        (s, data)
    });
    let (sum, back) = h.join().unwrap();
    println!("sum={} back={:?}", sum, back);

    let handles: Vec<_> = (0..5)
        .map(|i| {
            thread::spawn(move || {
                thread::sleep(Duration::from_millis(5 * (5 - i)));
                i * i
            })
        })
        .collect();
    let results: Vec<u64> = handles.into_iter().map(|h| h.join().unwrap()).collect();
    println!("{:?}", results);

    let bad = thread::spawn(|| {
        if true {
            panic!("boom in thread");
        }
        5
    });
    match bad.join() {
        Ok(v) => println!("ok {}", v),
        Err(e) => {
            if let Some(s) = e.downcast_ref::<&str>() {
                println!("thread panicked with: {}", s);
            } else if let Some(s) = e.downcast_ref::<String>() {
                println!("thread panicked with String: {}", s);
            } else {
                println!("thread panicked");
            }
        }
    }

    let bad2 = thread::spawn(|| {
        let n = 7;
        if n > 0 {
            panic!("code {}", n);
        }
    });
    let r = bad2.join();
    println!("is_err={}", r.is_err());
    if let Err(e) = r {
        println!("{:?}", e.downcast_ref::<String>());
    }

    let b = thread::Builder::new().name("worker".to_string());
    let h = b
        .spawn(|| {
            let t = thread::current();
            t.name().map(|s| s.to_string())
        })
        .unwrap();
    println!("{:?}", h.join().unwrap());
    println!("main name: {:?}", thread::current().name());

    let h = thread::spawn(|| {
        let _n = Noisy("in-thread");
        println!("thread body");
    });
    h.join().unwrap();
    println!("joined");

    let id1 = thread::current().id();
    let id2 = thread::spawn(|| thread::current().id()).join().unwrap();
    println!("ids differ: {}", id1 != id2);
    println!("finished: {}", thread::spawn(|| ()).join().is_ok());
}
