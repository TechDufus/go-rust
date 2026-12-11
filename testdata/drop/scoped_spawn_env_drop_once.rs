// std::thread::scope spawns: the thread owns its closure env and drops it
// once; Scope::spawn passing `f` on does not drop it again (crossbeam-utils'
// WaitGroup counted every drop).
use std::sync::atomic::{AtomicUsize, Ordering};

struct Noisy(usize);
impl Drop for Noisy {
    fn drop(&mut self) {
        DROPS.fetch_add(1, Ordering::SeqCst);
    }
}
static DROPS: AtomicUsize = AtomicUsize::new(0);

fn main() {
    let n = AtomicUsize::new(0);
    std::thread::scope(|s| {
        for i in 0..4 {
            let w = Noisy(i);
            let n = &n;
            s.spawn(move || {
                n.fetch_add(1, Ordering::SeqCst);
                drop(w);
            });
        }
    });
    println!("{} {}", n.load(Ordering::SeqCst), DROPS.load(Ordering::SeqCst));
    std::thread::scope(|s| {
        for i in 0..3 {
            let w = Noisy(i);
            s.spawn(move || {
                let _keep = &w;
            });
        }
    });
    println!("{}", DROPS.load(Ordering::SeqCst));
}
