//~ E0382
fn take(_: String) {}
fn main() {
    let c = std::env::args().count() > 5;
    let a = String::from("a");
    if c {
        take(a);
    }
    println!("{}", a); // E0382: maybe moved
    let b = String::from("b");
    if c {
        take(b);
        return;
    }
    println!("{}", b); // fine: that branch returns
    let d = String::from("d");
    if c {
        take(d);
    } else {
        take(d); // fine: sibling branch
    }
    let e = String::from("e");
    match c {
        true => take(e),
        false => {}
    }
    let _ = e.len(); // E0382
    let f = String::from("f");
    let g = || take(f);
    g();
    let _ = f.len(); // E0382: moved into closure
    let mut h = String::from("h");
    if c {
        take(h);
        h = String::new();
    }
    let _ = h.len(); // fine: reinitialized
    for _ in 0..1 {
        let s = String::new();
        take(s); // fine: loop-local
    }
    if let Some(v) = Some(String::new()) {
        take(v); // fine: branch-local binding
    }
}
