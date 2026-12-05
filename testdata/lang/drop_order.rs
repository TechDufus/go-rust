struct Noisy(&'static str);

impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn make() -> Noisy {
    let _tmp = Noisy("tmp");
    Noisy("made")
}

fn main() {
    let _a = Noisy("a");
    {
        let _b = Noisy("b");
        println!("inner scope");
    }
    let c = Noisy("c");
    drop(c);
    let m = make();
    println!("got {}", m.0);
    let v = vec![Noisy("v1"), Noisy("v2")];
    println!("vec built {}", v.len());
    let mut r = Noisy("r1");
    r = Noisy("r2");
    println!("end of main {}", r.0);
}
