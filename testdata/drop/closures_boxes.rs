// Values captured by `move` closures drop with the closure; FnOnce bodies
// consume them; Box<dyn Fn> and Box<dyn Trait> run destructors.
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn run_once<F: FnOnce() -> usize>(f: F) -> usize {
    println!("run_once start");
    let r = f();
    println!("run_once end");
    r
}

fn make_counter(n: N) -> impl Fn() -> usize {
    move || { let held = &n; held.0.len() }
}

fn boxed(n: N) -> Box<dyn Fn(i32) -> i32> {
    Box::new(move |x| {
        let held = &n;
        println!("boxed closure sees {}", held.0);
        x + 1
    })
}

trait Job {
    fn run(&self);
}
struct Print(N);
impl Job for Print {
    fn run(&self) {
        println!("job {}", (self.0).0);
    }
}

fn main() {
    println!("== move closure dropped with owner");
    {
        let a = N("cap-a");
        let f = move || { let held = &a; held.0.len() };
        println!("call {}", f());
        println!("end of block");
    }

    println!("== closure consumed by value");
    {
        let b = N("cap-b");
        let f = move || {
            let inner = b;
            println!("closure owns {}", inner.0);
            inner.0.len()
        };
        println!("result {}", run_once(f));
        println!("after run_once");
    }

    println!("== closure captured and dropped early");
    {
        let c = N("cap-c");
        let f = move || { let held = &c; held.0.len() };
        drop(f);
        println!("closure dropped");
    }

    println!("== returned closure");
    {
        let counter = make_counter(N("counter"));
        println!("count {}", counter());
        println!("count {}", counter());
    }

    println!("== boxed closure");
    {
        let f = boxed(N("boxed-cap"));
        println!("result {}", f(1));
        println!("result {}", f(2));
    }

    println!("== non-move closure borrows");
    {
        let d = N("borrowed");
        let f = || d.0.len();
        println!("len {}", f());
        println!("still owned {}", d.0);
    }

    println!("== trait objects");
    {
        let jobs: Vec<Box<dyn Job>> = vec![Box::new(Print(N("job1"))), Box::new(Print(N("job2")))];
        for j in &jobs {
            j.run();
        }
        println!("jobs done");
    }

    println!("== closure arguments");
    {
        let take = |n: N| println!("took {}", n.0);
        take(N("arg1"));
        println!("after take");
        let apply = |f: &dyn Fn(&N), n: N| {
            f(&n);
            println!("apply end");
        };
        apply(&|n| println!("saw {}", n.0), N("arg2"));
    }
    println!("== done");
}
