use rayon_core::{join, scope, spawn, ThreadPoolBuilder};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::mpsc::channel;
use std::sync::Mutex;

fn fib(n: u64) -> u64 {
    if n < 2 {
        return n;
    }
    let (a, b) = join(|| fib(n - 1), || fib(n - 2));
    a + b
}

fn main() {
    let pool = ThreadPoolBuilder::new().num_threads(3).thread_name(|i| format!("probe-{}", i)).build().unwrap();
    println!("{}", pool.current_num_threads());
    println!("{}", pool.install(|| rayon_core::current_num_threads()));
    println!("{}", pool.install(|| fib(20)));
    let (a, b) = pool.join(|| 1 + 1, || "two");
    println!("{} {}", a, b);
    println!("{}", pool.install(|| rayon_core::current_thread_index().is_some()));
    println!("{:?}", rayon_core::current_thread_index());
    println!("{}", pool.install(|| std::thread::current().name().unwrap_or("").starts_with("probe-")));

    let counter = AtomicUsize::new(0);
    let results = Mutex::new(Vec::new());
    pool.scope(|s| {
        for i in 0..10 {
            let counter = &counter;
            let results = &results;
            s.spawn(move |_| {
                counter.fetch_add(i, Ordering::SeqCst);
                results.lock().unwrap().push(i * i);
            });
        }
    });
    let mut r = results.into_inner().unwrap();
    r.sort();
    println!("{} {:?}", counter.load(Ordering::SeqCst), r);

    let (tx, rx) = channel();
    pool.spawn(move || tx.send(99).unwrap());
    println!("{}", rx.recv().unwrap());

    let total = AtomicUsize::new(0);
    scope(|s| {
        s.spawn(|s2| {
            total.fetch_add(1, Ordering::SeqCst);
            s2.spawn(|_| {
                total.fetch_add(10, Ordering::SeqCst);
            });
        });
    });
    rayon_core::scope_fifo(|s| {
        s.spawn_fifo(|_| {
            total.fetch_add(100, Ordering::SeqCst);
        });
    });
    println!("{}", total.load(Ordering::SeqCst));
    let (tx, rx) = channel();
    spawn(move || tx.send("global").unwrap());
    println!("{}", rx.recv().unwrap());
    println!("{}", ThreadPoolBuilder::new().num_threads(0).build().is_ok());
    let err = ThreadPoolBuilder::new().build_global().is_ok();
    println!("{}", err);
    println!("{}", ThreadPoolBuilder::new().build_global().is_err());
}
