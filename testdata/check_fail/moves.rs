//~ E0382
struct Token(u32);

fn consume(_t: Token) {}

fn main() {
    let s = String::from("hi");
    let t = s;
    println!("{} {}", s, t); // E0382: s was moved

    let tok = Token(1);
    consume(tok);
    let Token(n) = tok; // E0382

    let v = vec![1, 2, 3];
    for x in v {
        println!("{} {}", x, n);
    }
    println!("{}", v.len()); // E0382: the loop consumed v

    // Not errors: reinitialization, and `let _ =` of a moved place.
    let mut w = String::new();
    drop(w);
    w = String::from("again");
    let _ = w;
    let m = Token(2);
    drop(m);
    let _ = m;
}
