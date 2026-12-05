//~ E0525
struct X;
fn foo<T>(_: T) {}
fn bar<T: Fn(u32)>(_: T) {}
fn requires_fn<F: Fn()>(_: F) {}
fn requires_mut<F>(_: F) where F: FnMut() {}
fn main() {
    let x = X;
    let closure = |_| foo(x);
    bar(closure);
    let mut value = 0;
    let mut func = || value += 1;
    requires_fn(&func);
    let s = String::new();
    let once = move || drop(s);
    requires_mut(once);
    // fine: kinds that satisfy the bound, inline closures, FnMut where FnMut
    let mut n = 0;
    let inc = || n += 1;
    requires_mut(inc);
    let k = 5;
    let read = || { let _ = k; };
    requires_fn(read);
    requires_fn(&read);
    let t = String::new();
    let by_move = move || { let _ = t.len(); };
    requires_fn(by_move);
}
