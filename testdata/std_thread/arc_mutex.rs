use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, AtomicI64, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex, RwLock};
use std::thread;

struct Account {
    balance: Mutex<i64>,
}

fn main() {
    let counter = Arc::new(Mutex::new(0));
    let mut handles = vec![];
    for _ in 0..8 {
        let counter = Arc::clone(&counter);
        handles.push(thread::spawn(move || {
            for _ in 0..100 {
                let mut n = counter.lock().unwrap();
                *n += 1;
            }
        }));
    }
    for h in handles {
        h.join().unwrap();
    }
    println!("Result: {}", *counter.lock().unwrap());
    println!("strong = {}", Arc::strong_count(&counter));
    println!("{:?}", counter);

    let m = Mutex::new(vec![1, 2, 3]);
    {
        let mut g = m.lock().unwrap();
        g.push(4);
        println!("{:?} len {}", *g, g.len());
        println!("try_lock while held: {}", m.try_lock().is_err());
    }
    println!("try_lock after: {}", m.try_lock().is_ok());
    let v = m.into_inner().unwrap();
    println!("{:?}", v);

    let mut m2 = Mutex::new(5);
    *m2.get_mut().unwrap() += 1;
    println!("{:?}", m2);
    println!("{}", m2.lock().unwrap());

    let lock = RwLock::new(5usize);
    {
        let r1 = lock.read().unwrap();
        let r2 = lock.read().unwrap();
        println!("readers {} {}", *r1, *r2);
        println!("try_write while read: {}", lock.try_write().is_err());
    }
    {
        let mut w = lock.write().unwrap();
        *w += 10;
    }
    println!("{:?}", lock);
    println!("{}", lock.into_inner().unwrap());

    let hits = Arc::new(AtomicUsize::new(0));
    let flag = Arc::new(AtomicBool::new(false));
    let hs: Vec<_> = (0..4)
        .map(|i| {
            let hits = hits.clone();
            let flag = flag.clone();
            thread::spawn(move || {
                for _ in 0..250 {
                    hits.fetch_add(1, Ordering::SeqCst);
                }
                if i == 3 {
                    flag.store(true, Ordering::Release);
                }
            })
        })
        .collect();
    for h in hs {
        h.join().unwrap();
    }
    println!("{} {}", hits.load(Ordering::SeqCst), flag.load(Ordering::Acquire));

    let a = AtomicI64::new(10);
    println!("{}", a.swap(20, Ordering::SeqCst));
    println!("{:?}", a.compare_exchange(20, 30, Ordering::SeqCst, Ordering::SeqCst));
    println!("{:?}", a.compare_exchange(20, 40, Ordering::SeqCst, Ordering::SeqCst));
    println!("{}", a.fetch_sub(5, Ordering::SeqCst));
    println!("{}", a.fetch_max(100, Ordering::SeqCst));
    println!("{:?}", a);
    println!("{}", a.into_inner());

    let acct = Arc::new(Account { balance: Mutex::new(100) });
    let a2 = Arc::clone(&acct);
    let t = thread::spawn(move || {
        let mut b = a2.balance.lock().unwrap();
        *b -= 30;
        *b
    });
    println!("after withdraw: {}", t.join().unwrap());
    println!("balance: {}", acct.balance.lock().unwrap());

    let poisoned = Arc::new(Mutex::new(1));
    let p2 = Arc::clone(&poisoned);
    let r = thread::spawn(move || {
        let _g = p2.lock().unwrap();
        panic!("poison it");
    })
    .join();
    println!("join err: {}", r.is_err());
    println!("is_poisoned: {}", poisoned.is_poisoned());
    match poisoned.lock() {
        Ok(_) => println!("locked"),
        Err(e) => println!("poisoned, value = {}", *e.into_inner()),
    }
    println!("{:?}", poisoned);

    let shared: Arc<RwLock<HashMap<i32, i32>>> = Arc::new(RwLock::new(HashMap::new()));
    let ws: Vec<_> = (0..4)
        .map(|i| {
            let s = Arc::clone(&shared);
            thread::spawn(move || {
                s.write().unwrap().insert(i, i * i);
            })
        })
        .collect();
    for w in ws {
        w.join().unwrap();
    }
    let map = shared.read().unwrap();
    let mut keys: Vec<_> = map.iter().collect();
    keys.sort();
    println!("{:?}", keys);
}
