//~ E0373
use std::thread;
fn needs_static<F: Fn() + 'static>(_f: F) {}
fn needs_where<F>(_f: F) where F: FnOnce() + 'static {}
fn spawned() {
    let mut books = vec![1, 2, 3];
    thread::spawn(|| books.push(4));
}
fn boxed() -> Box<dyn Fn() -> i32> {
    let x = 5;
    Box::new(|| x)
}
fn returned<'a>(x: &'a u8) -> impl Fn() -> &'a u8 + 'a {
    || x
}
fn bound() {
    let n = 3u8;
    needs_static(|| {
        let _m = n;
    });
    let s = String::new();
    needs_where(|| {
        let _ = &s;
    });
}
fn early(flag: bool) -> Box<dyn Fn() -> u8> {
    let y = 1u8;
    if flag {
        return Box::new(|| y);
    }
    Box::new(move || y)
}
// fine: move closures, values moved in, derefs of borrowed data, closures
// that do not escape
fn fine(r: &u8) -> impl Fn() -> u8 + '_ {
    let v = vec![1u8];
    needs_static(move || {
        let _ = &v;
    });
    let s = String::new();
    needs_static(|| drop(s.clone()));
    let local = 2u8;
    let c = || local + 1;
    let _ = c();
    || *r
}
fn moved_in() -> impl FnOnce() -> String {
    let s = String::from("x");
    || s
}
fn main() {
    spawned();
    let _ = boxed();
    let _ = returned(&1);
    bound();
    let _ = early(true);
    let _ = fine(&3);
    let _ = moved_in();
}
