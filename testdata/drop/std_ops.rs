use std::collections::HashMap;
use std::rc::Rc;
use std::cell::RefCell;

#[derive(Debug)]
struct N(String);
impl N {
    fn new(s: &str) -> N { N(s.to_string()) }
}
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}
impl Clone for N {
    fn clone(&self) -> N {
        println!("clone {}", self.0);
        N(format!("{}'", self.0))
    }
}

struct Builder {
    parts: Vec<N>,
}
impl Builder {
    fn new() -> Self { Builder { parts: Vec::new() } }
    fn add(mut self, s: &str) -> Self {
        self.parts.push(N::new(s));
        self
    }
    fn build(self) -> Vec<N> { self.parts }
}

struct Config {
    a: N,
    b: N,
    c: N,
}

trait Shape {
    fn name(&self) -> String;
    fn consume(self: Box<Self>) -> N;
}
struct Sq(N);
impl Shape for Sq {
    fn name(&self) -> String { format!("sq {}", (self.0).0) }
    fn consume(self: Box<Self>) -> N { println!("consuming"); N::new("from-sq") }
}

fn gen<T: std::fmt::Debug>(t: T) -> T {
    println!("gen {:?}", t);
    t
}

fn main() {
    println!("== builder");
    {
        let v = Builder::new().add("b1").add("b2").build();
        println!("built {}", v.len());
    }
    println!("== struct update");
    {
        let base = Config { a: N::new("base.a"), b: N::new("base.b"), c: N::new("base.c") };
        let c2 = Config { a: N::new("new.a"), ..base };
        println!("c2 {}", c2.a.0);
    }
    println!("== struct update temp");
    {
        let c2 = Config { a: N::new("new2.a"), ..Config { a: N::new("tmp.a"), b: N::new("tmp.b"), c: N::new("tmp.c") } };
        println!("c2 {}", c2.b.0);
    }
    println!("== box self");
    {
        let b: Box<dyn Shape> = Box::new(Sq(N::new("sq")));
        println!("{}", b.name());
        let n = b.consume();
        println!("got {}", n.0);
    }
    println!("== generic");
    {
        let x = gen(N::new("gen"));
        println!("after gen {}", x.0);
    }
    println!("== collect map");
    {
        let v = vec![N::new("m0"), N::new("m1")];
        let w: Vec<String> = v.iter().map(|n| n.0.clone()).collect();
        println!("w {:?}", w);
        let u: Vec<N> = v.into_iter().map(|n| N(format!("{}!", n.0))).collect();
        println!("u {}", u.len());
    }
    println!("== clone");
    {
        let a = N::new("orig");
        let b = a.clone();
        let v = vec![a.clone(), b.clone()];
        println!("v {}", v.len());
    }
    println!("== retain / dedup / sort");
    {
        let mut v = vec![N::new("r3"), N::new("r1"), N::new("r2"), N::new("r1")];
        v.retain(|n| n.0 != "r2");
        println!("retained");
        v.sort_by(|a, b| a.0.cmp(&b.0));
        println!("sorted");
        v.dedup_by(|a, b| a.0 == b.0);
        println!("deduped");
    }
    println!("== extend / append / split_off");
    {
        let mut a = vec![N::new("a0")];
        let mut b = vec![N::new("b0"), N::new("b1")];
        a.append(&mut b);
        println!("appended {} {}", a.len(), b.len());
        let tail = a.split_off(1);
        println!("split {} {}", a.len(), tail.len());
        a.extend(tail);
        println!("extended {}", a.len());
    }
    println!("== array into_iter");
    {
        let arr = [N::new("x0"), N::new("x1"), N::new("x2")];
        for n in arr {
            println!("n {}", n.0);
            if n.0 == "x1" { break; }
        }
        println!("after");
    }
    println!("== slice patterns");
    {
        let v = vec![N::new("sp0"), N::new("sp1"), N::new("sp2")];
        match v.as_slice() {
            [first, rest @ ..] => println!("first {} rest {}", first.0, rest.len()),
            [] => {}
        }
        let arr = [N::new("ap0"), N::new("ap1"), N::new("ap2")];
        let [x, _, z] = arr;
        println!("x {} z {}", x.0, z.0);
    }
    println!("== guards");
    {
        let o = Some(N::new("guard"));
        match o {
            Some(n) if n.0.len() > 100 => println!("long {}", n.0),
            Some(n) => println!("short {}", n.0),
            None => {}
        }
        println!("after guard");
    }
    println!("== hashmap entry");
    {
        let mut m: HashMap<&str, Vec<N>> = HashMap::new();
        m.entry("k").or_default().push(N::new("e0"));
        m.entry("k").or_default().push(N::new("e1"));
        println!("entries {}", m["k"].len());
    }
    println!("== shared mutable");
    {
        let shared = Rc::new(RefCell::new(Vec::new()));
        let s2 = Rc::clone(&shared);
        s2.borrow_mut().push(N::new("sh0"));
        shared.borrow_mut().push(N::new("sh1"));
        drop(s2);
        println!("len {}", shared.borrow().len());
    }
    println!("== done");
}
