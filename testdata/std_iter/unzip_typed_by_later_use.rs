// `let (workers, stealers): (Vec<_>, Vec<_>) = (0..Ord::min(n, 8)).map(..).unzip()`
// where the element type is fixed only by a later
// `stealers.into_iter().map(ThreadInfo::new)` (rayon-core's Registry::new):
// Worker::new_fifo() gets T = JobRef.
use std::marker::PhantomData;
use std::sync::Arc;

struct Worker<T> {
    items: Vec<T>,
}
struct Stealer<T> {
    n: usize,
    _m: PhantomData<T>,
}

impl<T> Worker<T> {
    fn new_fifo() -> Worker<T> {
        Worker { items: Vec::new() }
    }
    fn new_lifo() -> Worker<T> {
        Worker { items: Vec::new() }
    }
    fn stealer(&self) -> Stealer<T> {
        Stealer { n: self.items.len() + 7, _m: PhantomData }
    }
    fn push(&mut self, t: T) {
        self.items.push(t);
    }
}

#[derive(Debug, Clone, Copy)]
struct JobRef(u64);

struct ThreadInfo {
    stealer: Stealer<JobRef>,
}

impl ThreadInfo {
    fn new(stealer: Stealer<JobRef>) -> ThreadInfo {
        ThreadInfo { stealer }
    }
}

struct Registry {
    thread_infos: Vec<ThreadInfo>,
}

fn new_registry<S: Copy>(_s: S, n: usize) -> Arc<Registry> {
    let n_threads = Ord::min(n, 8);
    let breadth_first = n_threads > 2;
    let (mut workers, stealers): (Vec<_>, Vec<_>) = (0..n_threads)
        .map(|_| {
            let worker = if breadth_first { Worker::new_fifo() } else { Worker::new_lifo() };
            let stealer = worker.stealer();
            (worker, stealer)
        })
        .unzip();
    let registry = Arc::new(Registry {
        thread_infos: stealers.into_iter().map(ThreadInfo::new).collect(),
    });
    for (i, w) in workers.iter_mut().enumerate() {
        w.push(JobRef(i as u64));
    }
    println!("{:?}", workers.iter().map(|w| w.items[0]).collect::<Vec<_>>());
    registry
}

fn main() {
    let r = new_registry(1u8, 3);
    println!("{} {}", r.thread_infos.len(), r.thread_infos[2].stealer.n);
}
