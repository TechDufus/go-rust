use std::cell::RefCell;
use std::collections::BTreeMap;
use std::sync::mpsc::{self, Receiver, Sender};
use std::sync::{Arc, Mutex};
use std::thread::{self, JoinHandle};

type Job = Box<dyn FnOnce() -> u64 + Send + 'static>;

struct Pool {
    workers: Vec<JoinHandle<u32>>,
    sender: Option<Sender<Job>>,
    results: Receiver<u64>,
}

impl Pool {
    fn new(n: usize) -> Pool {
        let (tx, rx) = mpsc::channel::<Job>();
        let (rtx, rrx) = mpsc::channel::<u64>();
        let rx = Arc::new(Mutex::new(rx));
        let mut workers = Vec::new();
        for _ in 0..n {
            let rx = Arc::clone(&rx);
            let rtx = rtx.clone();
            workers.push(thread::spawn(move || {
                let mut done = 0;
                loop {
                    let job = rx.lock().unwrap().recv();
                    match job {
                        Ok(job) => {
                            rtx.send(job()).unwrap();
                            done += 1;
                        }
                        Err(_) => break,
                    }
                }
                done
            }));
        }
        Pool { workers, sender: Some(tx), results: rrx }
    }

    fn submit<F: FnOnce() -> u64 + Send + 'static>(&self, f: F) {
        self.sender.as_ref().unwrap().send(Box::new(f)).unwrap();
    }

    fn finish(mut self) -> (Vec<u64>, u32) {
        drop(self.sender.take());
        let mut total_jobs = 0;
        for w in self.workers.drain(..) {
            total_jobs += w.join().unwrap();
        }
        let mut out: Vec<u64> = self.results.iter().collect();
        out.sort();
        (out, total_jobs)
    }
}

thread_local! {
    static COUNTER: RefCell<u32> = RefCell::new(0);
}

fn main() {
    let pool = Pool::new(3);
    for i in 1..=8u64 {
        pool.submit(move || (1..=i).product());
    }
    let (results, jobs) = pool.finish();
    println!("{:?} jobs={}", results, jobs);

    // pipeline: producer -> squarer -> collector
    let (tx1, rx1) = mpsc::channel::<i32>();
    let (tx2, rx2) = mpsc::channel::<i32>();
    let stage = thread::spawn(move || {
        for v in rx1 {
            tx2.send(v * v).unwrap();
        }
    });
    let producer = thread::spawn(move || {
        for i in 1..=5 {
            tx1.send(i).unwrap();
        }
    });
    let squares: Vec<i32> = rx2.iter().collect();
    producer.join().unwrap();
    stage.join().unwrap();
    println!("{:?}", squares);

    // shared map
    let map = Arc::new(Mutex::new(BTreeMap::new()));
    let hs: Vec<_> = (0..4)
        .map(|t| {
            let map = Arc::clone(&map);
            thread::spawn(move || {
                for i in 0..3 {
                    map.lock().unwrap().insert(t * 10 + i, t);
                }
            })
        })
        .collect();
    for h in hs {
        h.join().unwrap();
    }
    let m = map.lock().unwrap();
    println!("{} entries, first {:?}, last {:?}", m.len(), m.iter().next(), m.iter().next_back());
    drop(m);
    println!("arc strong = {}", Arc::strong_count(&map));

    // thread locals are per thread
    COUNTER.with(|c| *c.borrow_mut() += 5);
    let other = thread::spawn(|| {
        COUNTER.with(|c| *c.borrow_mut() += 1);
        COUNTER.with(|c| *c.borrow())
    })
    .join()
    .unwrap();
    println!("main={} other={}", COUNTER.with(|c| *c.borrow()), other);

    // panic in a worker does not take down others
    let results: Vec<Result<i32, String>> = (0..4)
        .map(|i| {
            thread::spawn(move || {
                if i == 2 {
                    panic!("worker {} failed", i);
                }
                i * 10
            })
        })
        .collect::<Vec<_>>()
        .into_iter()
        .map(|h| h.join().map_err(|e| e.downcast_ref::<String>().cloned().unwrap_or("?".to_string())))
        .collect();
    println!("{:?}", results);

    // scoped threads borrowing local state
    let words = vec!["alpha", "beta", "gamma"];
    let lens = Mutex::new(Vec::new());
    thread::scope(|s| {
        for (i, w) in words.iter().enumerate() {
            let lens = &lens;
            s.spawn(move || {
                lens.lock().unwrap().push((i, *w == "beta"));
            });
        }
    });
    let mut lens = lens.into_inner().unwrap();
    lens.sort();
    println!("{:?}", lens);

    // unpark / park handshake
    let flag = Arc::new(Mutex::new(false));
    let f2 = Arc::clone(&flag);
    let parked = thread::spawn(move || {
        while !*f2.lock().unwrap() {
            thread::park();
        }
        "woken"
    });
    *flag.lock().unwrap() = true;
    parked.thread().unpark();
    println!("{}", parked.join().unwrap());
}
