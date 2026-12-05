use std::ops::Add;

struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}
impl N {
    fn val(&self) -> i32 { println!("val {}", self.0); 1 }
    fn opt(&self) -> Option<&N> { Some(self) }
}
impl PartialEq for N {
    fn eq(&self, o: &N) -> bool { println!("eq {} {}", self.0, o.0); true }
}
impl Add for N {
    type Output = N;
    fn add(self, o: N) -> N { println!("add {} {}", self.0, o.0); N("sum") }
}

struct Pair { a: N, b: N }
struct Refs<'a> { r: &'a N }

fn mk(s: &'static str) -> N { println!("make {}", s); N(s) }
fn mkp(s: &'static str) -> Pair { println!("make pair {}", s); Pair { a: N("pa"), b: N("pb") } }
fn mkv(s: &'static str) -> Vec<N> { println!("make vec {}", s); vec![N("v0"), N("v1")] }
fn mko(s: &'static str) -> Option<N> { println!("make opt {}", s); Some(N("opt")) }
fn mkb(s: &'static str) -> Box<N> { println!("make box {}", s); Box::new(N("boxed")) }
fn use_mut(n: &mut N) { println!("use_mut {}", n.0); }
fn ret_temp() -> i32 {
    let _l = mk("ret.local");
    return mk("ret.temp").val();
}

fn main() {
    println!("== field of temp");
    {
        let x = mkp("f").a;
        println!("got {}", x.0);
    }
    println!("== &mut temp");
    {
        let y = &mut mk("mut");
        use_mut(y);
        use_mut(&mut mk("argmut"));
        println!("end");
    }
    println!("== struct ref ext");
    {
        let s = Refs { r: &mk("refs") };
        println!("r {}", s.r.0);
    }
    println!("== block init");
    {
        let x = { mk("blk"); 5 };
        println!("x {}", x);
        let y = { let t = mk("blk2"); t.val() };
        println!("y {}", y);
    }
    println!("== assignment temps");
    {
        let mut a = mk("a-old");
        a = N(if mk("rhs-temp").val() == 1 { "a-new" } else { "other" });
        println!("assigned {}", a.0);
    }
    println!("== return temp");
    println!("{}", ret_temp());
    println!("== field method on temp");
    {
        let v = mkp("fm").a.val();
        println!("v {}", v);
    }
    println!("== deref box");
    {
        let v = (*mkb("db")).val();
        println!("v {}", v);
        let n = *mkb("db2");
        println!("n {}", n.0);
    }
    println!("== index temp");
    {
        let v = mkv("ix")[1].val();
        println!("v {}", v);
    }
    println!("== operators");
    {
        let s = mk("l") + mk("r");
        println!("s {}", s.0);
        let e = mk("el") == mk("er");
        println!("e {}", e);
    }
    println!("== macros");
    {
        println!("fmt {}", mk("fmt").val());
        assert!(mk("as").val() == 1);
        assert_eq!(mk("aeq").val(), 1);
        let _ = mk("w").val();
        println!("end");
    }
    println!("== scrutinee ref");
    {
        if let Some(x) = mko("iflet").as_ref() {
            println!("in {}", x.0);
        }
        println!("after");
        for x in mkv("for").iter() {
            println!("it {}", x.0);
        }
        println!("after for");
        match &mk("matchref") {
            n => println!("m {}", n.0),
        }
        println!("after match");
        match mk("opt").opt() {
            Some(n) if n.val() == 2 => println!("two"),
            Some(n) => println!("some {}", n.0),
            None => {}
        }
        println!("after guard");
    }
    println!("== while let temp");
    {
        let mut count = 0;
        while let Some(n) = mko("wl").as_ref().filter(|_| count < 2) {
            println!("iter {} {}", count, n.0);
            count += 1;
        }
        println!("after while");
    }
    println!("== done");
}
