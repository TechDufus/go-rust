// Option and / or / xor / zip / filter drop the payload they discard, and an
// untyped `None.unwrap_or(d)` / `None.or(o)` takes its type from the argument.
#[derive(Debug)]
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn combinators() {
    let a = Some(N("filt")).filter(|n| n.0.len() > 10);
    println!("a {:?}", a.is_none());
    let b = Some(N("zip-a")).zip(None::<N>);
    println!("b {:?}", b.is_none());
    let c = Some(N("and-a")).and(Some(N("and-b")));
    println!("c {}", c.as_ref().unwrap().0);
    let d = None::<N>.and(Some(N("and-d")));
    println!("d {:?}", d.is_none());
    let e = Some(N("or-a")).or(Some(N("or-b")));
    println!("e {}", e.as_ref().unwrap().0);
    let f = Some(N("xor-a")).xor(Some(N("xor-b")));
    println!("f {:?}", f.is_none());
    let g: Option<N> = None;
    println!("g {}", g.unwrap_or_default_n().0);
    println!("end");
}

trait D { fn unwrap_or_default_n(self) -> N; }
impl D for Option<N> {
    fn unwrap_or_default_n(self) -> N { self.unwrap_or(N("dflt")) }
}
fn untyped_none() {
    let f = None.unwrap_or(N("dflt-f"));
    println!("f {}", f.0);
    let g = None.or(Some(String::from("g")));
    println!("{:?}", g);
    let h = None.unwrap_or(5u8);
    println!("{}", h);
}

fn main() {
    combinators();
    untyped_none();
}
