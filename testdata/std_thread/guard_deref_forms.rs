// Forms through MutexGuard / RwLock guards: assignment and compound
// assignment through `*lock()`, `&mut *g`, len / index, field update, and
// `&r.read().unwrap()` deref-coerced to `&str` through the guard.
use std::sync::{Mutex, RwLock};
struct P {
    x: i32,
}
fn main() {
    let m = Mutex::new(vec![1, 2, 3]);
    *m.lock().unwrap() = vec![4];
    {
        let mut g = m.lock().unwrap();
        g.push(5);
        let v = &mut *g;
        v.push(6);
        println!("{} {} {:?}", g.len(), g[0], *g);
    }
    let c = Mutex::new(0);
    *c.lock().unwrap() += 1;
    let p = Mutex::new(P { x: 1 });
    p.lock().unwrap().x += 2;
    let r = RwLock::new(String::from("a"));
    r.write().unwrap().push('b');
    let s: &str = &r.read().unwrap();
    println!("{} {} {}", c.lock().unwrap(), p.lock().unwrap().x, s.len());
    let g = m.into_inner().unwrap();
    println!("{:?}", g);
}
