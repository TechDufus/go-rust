// Reassignment drops the old value after the new one is evaluated; the mem
// functions and collection mutators hand ownership around without double
// drops.
use std::mem;

struct N(String);
impl N {
    fn new(s: &str) -> N {
        println!("make {}", s);
        N(s.to_string())
    }
}
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

struct Slot {
    cur: N,
    other: N,
}

fn swap_in(slot: &mut Slot, n: N) -> N {
    mem::replace(&mut slot.cur, n)
}

fn main() {
    println!("== reassignment");
    {
        let mut x = N::new("x1");
        x = N::new("x2");
        println!("assigned {}", x.0);
        x = N::new("x3");
        println!("assigned {}", x.0);
    }

    println!("== field assignment");
    {
        let mut s = Slot { cur: N::new("cur1"), other: N::new("other1") };
        s.cur = N::new("cur2");
        println!("field assigned");
        s.other = N::new("other2");
    }

    println!("== assign from itself");
    {
        let mut x = N::new("self1");
        x = {
            let t = N::new("tmp");
            println!("evaluating {}", t.0);
            N::new("self2")
        };
        println!("now {}", x.0);
    }

    println!("== replace");
    {
        let mut slot = Slot { cur: N::new("r.cur"), other: N::new("r.other") };
        let old = swap_in(&mut slot, N::new("r.new"));
        println!("old is {}", old.0);
        let _ = mem::replace(&mut slot.other, N::new("r.new2"));
        println!("replaced and discarded");
    }

    println!("== take");
    {
        let mut v = vec![N::new("t0"), N::new("t1")];
        let taken = mem::take(&mut v);
        println!("took {} left {}", taken.len(), v.len());
    }

    println!("== swap");
    {
        let mut a = N::new("swap.a");
        let mut b = N::new("swap.b");
        mem::swap(&mut a, &mut b);
        println!("a={} b={}", a.0, b.0);
    }

    println!("== drop and forget");
    {
        let d = N::new("explicit");
        let f = N::new("forgotten");
        let keep = N::new("keep");
        drop(d);
        println!("after drop");
        mem::forget(f);
        println!("after forget {}", keep.0);
    }

    println!("== option replace and assign");
    {
        let mut o = Some(N::new("o1"));
        o = None;
        println!("cleared {}", o.is_none());
        o = Some(N::new("o2"));
        let prev = o.replace(N::new("o3"));
        println!("prev {}", prev.is_some());
    }

    println!("== vec mutators");
    {
        let mut v = vec![N::new("v0"), N::new("v1"), N::new("v2"), N::new("v3"), N::new("v4")];
        let popped = v.pop();
        println!("popped {}", popped.as_ref().map(|n| n.0.as_str()).unwrap_or("-"));
        v.remove(0);
        println!("removed");
        v.truncate(2);
        println!("truncated");
        v.clear();
        println!("cleared");
        v.push(N::new("v5"));
        v[0] = N::new("v6");
        println!("index assigned");
    }

    println!("== swap_remove / insert / drain");
    {
        let mut v = vec![N::new("w0"), N::new("w1"), N::new("w2")];
        let r = v.swap_remove(0);
        println!("swap_removed {}", r.0);
        v.insert(0, N::new("w3"));
        let drained: Vec<N> = v.drain(..1).collect();
        println!("drained {}", drained.len());
    }
    println!("== done");
}
