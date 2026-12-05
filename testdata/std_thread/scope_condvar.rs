use std::sync::{Arc, Barrier, Condvar, Mutex, Once, OnceLock};
use std::thread;
use std::time::Duration;

static INIT: Once = Once::new();
static CONFIG: OnceLock<i32> = OnceLock::new();

fn main() {
    let mut data = vec![1, 2, 3, 4, 5, 6, 7, 8];
    let total = thread::scope(|s| {
        let (left, right) = data.split_at(4);
        let a = s.spawn(|| left.iter().sum::<i32>());
        let b = s.spawn(|| right.iter().sum::<i32>());
        a.join().unwrap() + b.join().unwrap()
    });
    println!("total {}", total);

    thread::scope(|s| {
        for chunk in data.chunks_mut(3) {
            s.spawn(move || {
                for x in chunk.iter_mut() {
                    *x *= 10;
                }
            });
        }
    });
    println!("{:?}", data);

    let mut counter = 0;
    let name = "outer";
    thread::scope(|s| {
        s.spawn(|| {
            println!("scoped sees {}", name);
        });
    });
    thread::scope(|s| {
        let h = s.spawn(|| {
            counter += 5;
            counter
        });
        println!("scoped result {}", h.join().unwrap());
    });
    println!("counter {}", counter);

    let results = Mutex::new(Vec::new());
    thread::scope(|s| {
        for i in 0..4 {
            let results = &results;
            s.spawn(move || {
                results.lock().unwrap().push(i * 2);
            });
        }
    });
    let mut r = results.into_inner().unwrap();
    r.sort();
    println!("{:?}", r);

    let pair = Arc::new((Mutex::new(false), Condvar::new()));
    let pair2 = Arc::clone(&pair);
    let h = thread::spawn(move || {
        thread::sleep(Duration::from_millis(20));
        let (lock, cvar) = &*pair2;
        *lock.lock().unwrap() = true;
        cvar.notify_one();
    });
    {
        let (lock, cvar) = &*pair;
        let mut ready = lock.lock().unwrap();
        while !*ready {
            ready = cvar.wait(ready).unwrap();
        }
        println!("ready = {}", *ready);
    }
    h.join().unwrap();

    let pair = Arc::new((Mutex::new(0), Condvar::new()));
    let p2 = Arc::clone(&pair);
    let h = thread::spawn(move || {
        for _ in 0..3 {
            thread::sleep(Duration::from_millis(5));
            let (l, c) = &*p2;
            *l.lock().unwrap() += 1;
            c.notify_all();
        }
    });
    {
        let (l, c) = &*pair;
        let g = c.wait_while(l.lock().unwrap(), |n| *n < 3).unwrap();
        println!("count reached {}", *g);
    }
    h.join().unwrap();

    let (l, c) = &*pair;
    let (g, res) = c.wait_timeout(l.lock().unwrap(), Duration::from_millis(10)).unwrap();
    println!("timed out: {} value {}", res.timed_out(), *g);
    drop(g);

    let barrier = Arc::new(Barrier::new(3));
    let order = Arc::new(Mutex::new(Vec::new()));
    let hs: Vec<_> = (0..3)
        .map(|i| {
            let b = Arc::clone(&barrier);
            let order = Arc::clone(&order);
            thread::spawn(move || {
                order.lock().unwrap().push((0, i));
                let r = b.wait();
                order.lock().unwrap().push((1, i));
                r.is_leader()
            })
        })
        .collect();
    let leaders = hs.into_iter().map(|h| h.join().unwrap()).filter(|l| *l).count();
    let order = order.lock().unwrap();
    let before_done = order.iter().take(3).all(|s| s.0 == 0);
    println!("leaders {} all-before-first {}", leaders, before_done);

    for _ in 0..3 {
        INIT.call_once(|| println!("init once"));
    }
    println!("{}", INIT.is_completed());
    println!("{:?}", CONFIG.get());
    println!("{}", CONFIG.get_or_init(|| 42));
    println!("{:?} {:?}", CONFIG.set(7), CONFIG.get());
}
