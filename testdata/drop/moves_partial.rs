// Moved-from bindings are not dropped; partially moved values drop only the
// parts that were not moved; conditional moves use dynamic drop flags.
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

struct Pair {
    a: N,
    b: N,
    c: N,
}

fn consume(n: N) {
    println!("consume {}", n.0);
}

fn pass(n: N) -> N {
    println!("pass {}", n.0);
    n
}

fn main() {
    println!("== moved into call");
    {
        let x = N("x");
        let y = N("y");
        consume(x);
        println!("after consume");
        let _ = &y;
    }

    println!("== moved through return");
    {
        let x = N("x");
        let y = pass(x);
        println!("got {}", y.0);
    }

    println!("== partial move out of struct");
    {
        let p = Pair { a: N("p.a"), b: N("p.b"), c: N("p.c") };
        let moved = p.b;
        println!("moved {}", moved.0);
        println!("end of block");
    }

    println!("== partial move by destructuring");
    {
        let p = Pair { a: N("q.a"), b: N("q.b"), c: N("q.c") };
        let Pair { a, .. } = p;
        println!("took {}", a.0);
    }

    println!("== partial move out of tuple");
    {
        let t = (N("t0"), N("t1"), 5);
        let first = t.0;
        println!("first {}", first.0);
    }

    println!("== conditional move");
    for flag in [true, false] {
        let c = N(if flag { "cond-true" } else { "cond-false" });
        if flag {
            consume(c);
        }
        println!("end of iteration {}", flag);
    }

    println!("== move in loop");
    {
        let items = vec![N("i0"), N("i1"), N("i2")];
        for it in items {
            println!("visit {}", it.0);
        }
        println!("after loop");
    }

    println!("== move then reinit");
    {
        let mut slot = N("slot1");
        consume(slot);
        slot = N("slot2");
        println!("reinit {}", slot.0);
    }

    println!("== late init");
    {
        let late;
        let flag = true;
        if flag {
            late = N("late");
        } else {
            late = N("never");
        }
        println!("initialized {}", late.0);
    }

    println!("== option take");
    {
        let mut o = Some(N("opt"));
        let taken = o.take();
        println!("taken {}", taken.is_some());
        println!("left {}", o.is_none());
    }

    println!("== struct move into field");
    {
        let inner = N("inner");
        let p = Pair { a: inner, b: N("b"), c: N("c") };
        println!("built {}", p.a.0);
    }
    println!("== done");
}
