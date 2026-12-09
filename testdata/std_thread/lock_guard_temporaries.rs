// Lock guards created as statement temporaries (`m.lock().unwrap().push(x);`,
// guards inside println! / let initializers / for iterators / closure and
// block tails) unlock at the end of their statement; guards bound by let or
// if-let stay held (another thread's try_lock fails); try_lock / try_read /
// try_write fail while held; a guard's Debug is the guarded value's.

#[allow(unused_imports, dead_code)]
mod logger {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::{Arc, Mutex, MutexGuard, RwLock};
    use std::thread;

    trait Log: Sync + Send {
        fn log(&self, msg: &str);
    }

    struct Collect {
        lines: Mutex<Vec<String>>,
    }

    impl Log for Collect {
        fn log(&self, msg: &str) {
            self.lines.lock().unwrap().push(msg.to_string());
        }
    }

    struct Nop;
    impl Log for Nop {
        fn log(&self, _: &str) {}
    }

    static LOGGER: Collect = Collect { lines: Mutex::new(Vec::new()) };
    static mut ACTIVE: &dyn Log = &Nop;
    static STATE: AtomicUsize = AtomicUsize::new(0);
    const UNINIT: usize = 0;
    const INITIALIZING: usize = 1;
    const INITIALIZED: usize = 2;

    fn set_logger(l: &'static dyn Log) -> Result<(), ()> {
        match STATE.compare_exchange(UNINIT, INITIALIZING, Ordering::Acquire, Ordering::Relaxed) {
            Ok(UNINIT) => {
                unsafe { ACTIVE = l };
                STATE.store(INITIALIZED, Ordering::Release);
                Ok(())
            }
            Err(INITIALIZING) => {
                while STATE.load(Ordering::Relaxed) == INITIALIZING {
                    std::hint::spin_loop();
                }
                Err(())
            }
            _ => Err(()),
        }
    }

    fn logger() -> &'static dyn Log {
        if STATE.load(Ordering::Acquire) != INITIALIZED {
            static NOP: Nop = Nop;
            &NOP
        } else {
            unsafe { ACTIVE }
        }
    }

    pub fn run() {
        println!("{:?}", set_logger(&LOGGER));
        println!("{:?}", set_logger(&LOGGER));
        logger().log("a");
        logger().log("b");
        println!("{:?}", LOGGER.lines.lock().unwrap());
    }
}

#[allow(unused_imports, dead_code)]
mod add_through_ref {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::{Arc, Mutex, MutexGuard, RwLock};
    use std::thread;

    struct C {
        lines: Mutex<Vec<String>>,
    }

    static S: C = C { lines: Mutex::new(Vec::new()) };

    fn add(c: &C, m: &str) {
        c.lines.lock().unwrap().push(m.to_string());
    }

    pub fn run() {
        let local = C { lines: Mutex::new(Vec::new()) };
        add(&local, "a");
        add(&local, "b");
        println!("{:?}", local.lines.lock().unwrap());
        add(&S, "x");
        add(&S, "y");
        println!("{:?}", S.lines.lock().unwrap());
    }
}

#[allow(unused_imports, dead_code)]
mod loop_and_debug {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::{Arc, Mutex, MutexGuard, RwLock};
    use std::thread;

    pub fn run() {
        let m = Mutex::new(vec![1i32]);
        let r = RwLock::new(0u32);
        for i in 0..3 {
            m.lock().unwrap().push(i);
            *r.write().unwrap() += i as u32;
            if i == 1 {
                m.lock().unwrap().push(10);
            }
        }
        let mut g: MutexGuard<Vec<i32>>;
        g = m.lock().unwrap();
        g.push(99);
        drop(g);
        println!("{:?} {}", m.lock().unwrap(), r.read().unwrap());
        let n = m.lock().unwrap().len();
        println!("{}", n);
    }
}

#[allow(unused_imports, dead_code)]
mod let_scoping {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::{Arc, Mutex, MutexGuard, RwLock};
    use std::thread;

    fn grab(m: &Mutex<Vec<i32>>) -> MutexGuard<'_, Vec<i32>> {
        m.lock().unwrap()
    }

    pub fn run() {
        let m = Mutex::new(vec![1i32]);
        let r = RwLock::new(5u32);
        let mut g = m.lock().unwrap();
        g.push(2);
        println!("held {}", m.try_lock().is_err());
        drop(g);
        let g2 = { m.lock().unwrap() };
        println!("block {} {:?}", m.try_lock().is_err(), g2);
        drop(g2);
        let mut g3 = grab(&m);
        g3.push(3);
        println!("fn {}", m.try_lock().is_err());
        drop(g3);
        let n = m.lock().unwrap().len();
        println!("{} {:?} {} {}", n, m.lock().unwrap(), r.read().unwrap(), m.try_lock().is_ok());
        let w = *r.write().unwrap() + 1;
        println!("{} {}", w, r.try_write().is_ok());
    }
}

#[allow(unused_imports, dead_code)]
mod for_over_guard {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::{Arc, Mutex, MutexGuard, RwLock};
    use std::thread;

    static S: Mutex<Vec<String>> = Mutex::new(Vec::new());

    pub fn run() {
        let m = Mutex::new(vec![1, 2, 3]);
        for x in m.lock().unwrap().iter() {
            print!("{} ", x);
        }
        println!("{}", m.try_lock().is_ok());
        S.lock().unwrap().push("a".to_string());
        for l in S.lock().unwrap().iter() {
            println!("{}", l);
        }
        let mut n = 0;
        for x in m.lock().unwrap().iter_mut() {
            *x += 1;
            n += 1;
        }
        println!("{} {:?}", n, m.lock().unwrap());
    }
}

#[allow(unused_imports, dead_code)]
mod held_across_threads {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::{Arc, Mutex, MutexGuard, RwLock};
    use std::thread;

    pub fn run() {
        let m = Arc::new(Mutex::new(vec![1]));
        let g = m.lock().unwrap();
        let m2 = Arc::clone(&m);
        let held = thread::spawn(move || m2.try_lock().is_err()).join().unwrap();
        println!("held while g lives: {}", held);
        drop(g);
        let m3 = Arc::clone(&m);
        println!("free after drop: {}", thread::spawn(move || m3.try_lock().is_ok()).join().unwrap());

        let g2 = m.lock().expect("lock");
        let m4 = Arc::clone(&m);
        println!("held via expect: {}", thread::spawn(move || m4.try_lock().is_err()).join().unwrap());
        drop(g2);

        if let Ok(mut g3) = m.try_lock() {
            g3.push(2);
            let m5 = Arc::clone(&m);
            println!("held in if-let: {}", thread::spawn(move || m5.try_lock().is_err()).join().unwrap());
        }
        println!("{:?} {}", m.lock().unwrap(), m.try_lock().is_ok());

        let r = Arc::new(RwLock::new(1u8));
        let w = r.write().unwrap();
        let r2 = Arc::clone(&r);
        println!("write held: {}", thread::spawn(move || r2.try_read().is_err()).join().unwrap());
        drop(w);
        let a = r.read().unwrap();
        let b = r.try_read().is_ok();
        println!("shared reads: {} {} {}", *a, b, r.try_write().is_err());
    }
}

fn main() {
    logger::run();
    add_through_ref::run();
    loop_and_debug::run();
    let_scoping::run();
    for_over_guard::run();
    held_across_threads::run();
}
