// Temporary lifetimes: `let _` vs `let _x`, expression statements, `if` and
// `while` conditions, `match` scrutinees, extended temporaries and tail
// expressions.
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}
impl N {
    fn val(&self) -> i32 {
        println!("val {}", self.0);
        1
    }
    fn me(&self) -> &N {
        self
    }
    fn flag(&self) -> bool {
        println!("flag {}", self.0);
        true
    }
}

fn make(s: &'static str) -> N {
    println!("make {}", s);
    N(s)
}

fn take_ref(n: &N, label: &str) {
    println!("take_ref {} {}", n.0, label);
}

fn tail_temp() -> i32 {
    let _local = make("tail.local");
    make("tail.temp").val()
}

fn block_tail() -> i32 {
    let x = {
        let _inner = make("block.inner");
        make("block.tail").val()
    };
    println!("block value {}", x);
    x
}

fn main() {
    println!("== let underscore");
    {
        let _ = make("wild");
        println!("after wild");
        let _named = make("named");
        println!("after named");
        let _ = N("place-underscore");
        let keep = make("kept");
        let _ = keep;
        println!("kept still alive");
    }

    println!("== expression statement");
    {
        make("stmt");
        println!("after stmt");
        make("stmt2").val();
        println!("after stmt2");
    }

    println!("== function argument temporaries");
    {
        take_ref(&make("arg"), "first");
        println!("after call");
        take_ref(make("chain").me(), "chain");
        println!("after chain");
    }

    println!("== extended temporary");
    {
        let r = &make("extended");
        println!("holding {}", r.0);
        let t = (&make("ext-a"), 1);
        println!("tuple {}", t.0 .0);
    }

    println!("== if condition");
    {
        if make("cond").flag() {
            println!("in then");
        }
        println!("after if");
        if make("cond2").flag() {
            println!("then2");
        } else {
            println!("else2");
        }
    }

    println!("== if let scrutinee");
    {
        if let Some(n) = Some(make("iflet")) {
            println!("in iflet {}", n.0);
        }
        println!("after iflet");
        if let 1 = make("iflet-val").val() {
            println!("matched");
        }
        println!("after iflet-val");
    }

    println!("== while condition");
    {
        let mut i = 0;
        while make("loop-cond").val() > i {
            println!("body {}", i);
            i += 1;
        }
        println!("after while");
    }

    println!("== match scrutinee");
    {
        match make("scrut").val() {
            1 => println!("one"),
            _ => println!("other"),
        }
        println!("after match");
        match make("scrut2").me().val() {
            _ => println!("arm"),
        }
        println!("after match2");
    }

    println!("== tail expression");
    println!("tail {}", tail_temp());
    println!("block {}", block_tail());

    println!("== nested call chain");
    {
        let v = make("a").val() + make("b").val();
        println!("sum {}", v);
    }

    println!("== short circuit");
    {
        let t = make("lhs").flag() && make("rhs").flag();
        println!("result {}", t);
        let f = false && make("skipped").flag();
        println!("result {}", f);
    }
    println!("== done");
}
