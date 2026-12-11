// E0597 for a `Box<dyn Trait>` holding a borrow of a local: only when the
// box escapes the local (a `'static` parameter, an outer binding). A plain
// `let x: Box<dyn Trait> = Box::new(&local);` used in scope is fine: the
// object lifetime is inferred in a fn body.
use std::fmt::Debug;
use std::io::Write;

fn keep(_: Box<dyn Debug>) {}

fn escapes_to_static_param() {
    let v = 5;
    let x: Box<dyn Debug> = Box::new(&v);
    keep(x);
}

fn escapes_to_outer_binding() {
    let x: Box<dyn Debug>;
    {
        let v = 5;
        x = Box::new(&v);
    }
    drop(x);
}

fn stays_in_scope() {
    let mut buf: Vec<u8> = Vec::new();
    let w: Box<dyn Write> = Box::new(&mut buf);
    drop(w);
    let v = 5;
    let d: Box<dyn Debug> = Box::new(&v);
    println!("{:?} {}", d, buf.len());
}

fn main() {
    escapes_to_static_param();
    escapes_to_outer_binding();
    stays_in_scope();
}
