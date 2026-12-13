// A loop with no `break` is `!`: as a closure's tail after returns and
// `continue 'outer` (tokio's current_thread block_on, whose result type is
// only fixed by a later match) it assigns nothing to the return place.
struct Core {
    n: u32,
    panicked: bool,
}

trait Poller {
    type Out;
    fn poll(&mut self, n: u32) -> Option<Self::Out>;
}

struct Unit;
impl Poller for Unit {
    type Out = ();
    fn poll(&mut self, n: u32) -> Option<()> {
        if n > 12 { Some(()) } else { None }
    }
}

struct Num(u32);
impl Poller for Num {
    type Out = u64;
    fn poll(&mut self, n: u32) -> Option<u64> {
        self.0 += 1;
        if n > 8 { Some(n as u64 * 100 + self.0 as u64) } else { None }
    }
}

struct Ctx {
    interval: u32,
}

struct Guard {
    core: Option<Box<Core>>,
    ctx: Ctx,
}

impl Guard {
    fn enter<F, R>(mut self, f: F) -> R
    where
        F: FnOnce(Box<Core>, &Ctx) -> (Box<Core>, R),
    {
        let core = self.core.take().unwrap();
        let (core, ret) = f(core, &self.ctx);
        println!("n={}", core.n);
        ret
    }

    fn block_on<P: Poller>(self, mut p: P) -> P::Out {
        let ret = self.enter(|mut core, context| {
            let step = context.interval;
            core.n += step - 3;
            'outer: loop {
                if core.n % 2 == 1 {
                    if let Some(v) = p.poll(core.n) {
                        return (core, Some(v));
                    }
                }
                for _ in 0..context.interval {
                    if core.panicked {
                        return (core, None);
                    }
                    core.n += 1;
                    if core.n % 5 == 0 {
                        continue 'outer;
                    }
                }
                core.n += 1;
            }
        });
        match ret {
            Some(ret) => ret,
            None => {
                panic!("block_on panicked");
            }
        }
    }
}

fn main() {
    let g = Guard { core: Some(Box::new(Core { n: 0, panicked: false })), ctx: Ctx { interval: 3 } };
    println!("{:?}", g.block_on(Unit));
    let g = Guard { core: Some(Box::new(Core { n: 1, panicked: false })), ctx: Ctx { interval: 3 } };
    println!("{:?}", g.block_on(Num(0)));
}
