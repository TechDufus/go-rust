// By-value Option / Result methods: the receiver is moved (a temp `Some(..)`
// is not dropped while its payload lives on), and the side the method
// discards drops in place: the unused default of unwrap_or / map_or on
// Some / Ok, the error payload on Err.
#[derive(Debug)]
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn r(ok: bool, t: &'static str) -> Result<N, N> {
    if ok { Ok(N(t)) } else { Err(N(t)) }
}

fn main() {
    results();
    options();
    println!("end");
}

fn results() {
    let a = r(false, "err-a").unwrap_or(N("dflt-a"));
    println!("a {}", a.0);
    let b = r(true, "ok-b").unwrap_or(N("dflt-b"));
    println!("b {}", b.0);
    let c = r(false, "err-c").map_or(1, |n| n.0.len());
    println!("c {}", c);
    let d = Some(N("some-d")).unwrap_or(N("dflt-d"));
    println!("d {}", d.0);
    let e = r(false, "err-e").ok();
    println!("e {}", e.is_none());
}

fn options() {
    let o1 = Some(N("o1"));
    let a = o1.unwrap();
    println!("a {}", a.0);
    let o2 = Some(N("o2"));
    let b = o2.unwrap_or(N("dflt-b"));
    println!("b {}", b.0);
    let c = Some(N("c")).unwrap_or_else(|| N("dflt-c"));
    println!("c {}", c.0);
    let d = Some(N("d")).map(|n| n.0.len());
    println!("d {:?}", d);
    let e = Some(N("e")).expect("x");
    println!("e {}", e.0);
    let g: N = Some(N("g")).unwrap_or_default_free();
    println!("g {}", g.0);
}
trait UD { fn unwrap_or_default_free(self) -> N; }
impl UD for Option<N> {
    fn unwrap_or_default_free(self) -> N { match self { Some(n) => n, None => N("none") } }
}
