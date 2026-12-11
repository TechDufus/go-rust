// A Result drops its live payload (Ok or Err) at scope end; consuming
// methods (`unwrap_or_else`, `map`), `?` and by-value `match` move it on
// instead, and a temporary only borrowed (`f().is_ok()`) drops at the
// statement end.
#[derive(Debug)]
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn mk(ok: bool, tag: &'static str) -> Result<N, N> {
    if ok { Ok(N(tag)) } else { Err(N(tag)) }
}

fn q(ok: bool) -> Result<usize, N> {
    let r = mk(ok, "q");
    let v = r?;
    Ok(v.0.len())
}

fn main() {
    let r = mk(false, "e1");
    let s = r.unwrap_or_else(|e| {
        println!("handling {}", e.0);
        N("fallback")
    });
    println!("got {}", s.0);
    println!("is_ok {}", mk(true, "tmp").is_ok());
    let m = mk(true, "m").map(|n| n.0.len());
    println!("{:?}", m);
    println!("{:?}", q(true));
    println!("{}", q(false).is_err());
    let kept = mk(true, "kept");
    match kept {
        Ok(n) => println!("ok {}", n.0),
        Err(n) => println!("err {}", n.0),
    }
    let o = mk(false, "dropped-by-ok").ok();
    println!("ok() {}", o.is_none());
    let e = mk(true, "dropped-by-err").err();
    println!("err() {}", e.is_none());
    let kept_ok = mk(true, "kept-by-ok").ok();
    println!("ok() some {}", kept_ok.is_some());
    let whole = mk(false, "whole");
    println!("end {}", whole.is_err());
}
