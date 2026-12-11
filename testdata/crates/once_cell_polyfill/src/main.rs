use once_cell_polyfill::sync::OnceLock;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::thread;

static GLOBAL: OnceLock<String> = OnceLock::new();
static CALLS: AtomicUsize = AtomicUsize::new(0);

fn config() -> &'static String {
    GLOBAL.get_or_init(|| {
        CALLS.fetch_add(1, Ordering::SeqCst);
        "initialized".to_string()
    })
}

fn main() {
    println!("{:?}", GLOBAL.get());
    println!("{}", config());
    println!("{}", config());
    println!("calls={}", CALLS.load(Ordering::SeqCst));
    println!("{:?}", GLOBAL.set("again".to_string()));
    println!("{:?}", GLOBAL.get());

    let mut cell: OnceLock<u32> = OnceLock::new();
    println!("{:?}", cell.get());
    println!("{:?}", cell.get_mut());
    println!("{:?}", cell.set(5));
    println!("{:?}", cell.set(6));
    if let Some(v) = cell.get_mut() {
        *v += 10;
    }
    println!("{:?}", cell.get());
    println!("{:?} {:?}", cell.take(), cell.get());
    println!("{:?}", cell.get_or_init(|| 99));
    println!("{:?}", cell.into_inner());

    let from: OnceLock<&str> = OnceLock::from("preset");
    println!("{:?}", from.get());

    let shared: &'static OnceLock<usize> = Box::leak(Box::new(OnceLock::new()));
    let handles: Vec<_> = (0..8)
        
        .map(|_| thread::spawn(move || *shared.get_or_init(|| 1000)))
        .collect();
    let vals: Vec<usize> = handles.into_iter().map(|h| h.join().unwrap()).collect();
    println!("{:?}", vals);
}
