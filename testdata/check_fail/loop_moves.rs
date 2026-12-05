//~ E0382
fn take(_: String) {}
fn main() {
    let c = std::env::args().count() > 5;
    let a = String::from("a");
    for _ in 0..2 {
        take(a); // E0382: previous iteration
    }
    let b = String::from("b");
    loop {
        take(b); // fine: breaks
        break;
    }
    let mut d = String::from("d");
    while c {
        take(d); // fine: reinitialized
        d = String::new();
    }
    let e = String::from("e");
    for _ in 0..2 {
        if c {
            take(e); // fine: returns
            return;
        }
    }
    let f = String::from("f");
    for _ in 0..2 {
        for _ in 0..2 {
            if c {
                take(f); // E0382 once
            }
        }
    }
    let g = String::from("g");
    loop {
        if c {
            take(g); // fine: breaks after the move
            break;
        }
    }
    println!("{}", d);
}
