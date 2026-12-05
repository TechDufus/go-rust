// Early exits (return, `?`, break, continue, labeled break) drop exactly the
// values live at that point, innermost scope first.
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn make(s: &'static str) -> N {
    println!("make {}", s);
    N(s)
}

fn early_return(flag: bool) -> i32 {
    let _a = make("ret.a");
    if flag {
        let _b = make("ret.b");
        return 1;
    }
    let _c = make("ret.c");
    2
}

fn question(ok: bool) -> Result<i32, String> {
    let _guard = make("q.guard");
    let v = fallible(ok)?;
    let _after = make("q.after");
    Ok(v)
}

fn fallible(ok: bool) -> Result<i32, String> {
    let _t = make("fallible.local");
    if ok {
        Ok(10)
    } else {
        Err("bad".to_string())
    }
}

fn args_early(flag: bool) -> Option<(N, N)> {
    let pair = (make("args.first"), if flag { Some(make("args.second")) } else { None }?);
    Some(pair)
}

fn loops() {
    for i in 0..4 {
        let _it = make(["l0", "l1", "l2", "l3"][i]);
        if i == 1 {
            println!("continue");
            continue;
        }
        if i == 2 {
            println!("break");
            break;
        }
        println!("body {}", i);
    }
    println!("after for");
}

fn labeled() {
    'outer: for i in 0..3 {
        let _o = make(["o0", "o1", "o2"][i]);
        for j in 0..3 {
            let _inner = make(["i0", "i1", "i2"][j]);
            if j == 1 {
                println!("continue outer");
                continue 'outer;
            }
            if i == 1 {
                println!("break outer");
                break 'outer;
            }
        }
    }
    println!("after labeled");
}

fn loop_value() -> N {
    let mut n = 0;
    loop {
        let t = make("lv.temp");
        n += 1;
        if n == 2 {
            println!("returning from loop");
            break make("lv.result");
        }
        drop(t);
    }
}

fn block_value() -> usize {
    let r = 'blk: {
        let _x = make("blk.x");
        if true {
            break 'blk 7;
        }
        let _y = make("blk.y");
        8
    };
    r
}

fn main() {
    println!("== early return");
    println!("-> {}", early_return(true));
    println!("-> {}", early_return(false));

    println!("== question mark");
    println!("-> {:?}", question(true));
    println!("-> {:?}", question(false));

    println!("== partially built tuple");
    println!("-> {}", args_early(true).is_some());
    println!("-> {}", args_early(false).is_some());

    println!("== loops");
    loops();

    println!("== labeled");
    labeled();

    println!("== loop value");
    let v = loop_value();
    println!("got {}", v.0);

    println!("== labeled block");
    println!("-> {}", block_value());
    println!("== done");
}
