//~ E0382
// Calling a closure that moves a captured value (FnOnce) moves the closure.
struct S;
fn take(_: S) {}
fn main() {
    let s = S;
    let tick = move || take(s);
    tick();
    tick();
    let t = S;
    let blk = || { let _x = t; };
    blk();
    blk();
    // fine: Fn and FnMut closures called twice
    let u = S;
    let look = || { let _ = &u; };
    look();
    look();
    let mut n = 0;
    let mut inc = || n += 1;
    inc();
    inc();
    let v = S;
    let once = move || take(v);
    once();
}
