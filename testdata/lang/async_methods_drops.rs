// async methods on `&mut self`, `?` in an async fn, locals dropped when the
// body finishes, async blocks borrowing or moving their captures.
use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll};

struct Yield(bool);
impl Future for Yield {
    type Output = ();
    fn poll(mut self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<()> {
        if self.0 {
            Poll::Ready(())
        } else {
            self.0 = true;
            Poll::Pending
        }
    }
}

struct Noisy(&'static str);
impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

struct Acc {
    total: i64,
}
impl Acc {
    async fn add(&mut self, n: i64) -> i64 {
        Yield(false).await;
        self.total += n;
        self.total
    }
}

async fn parse(s: &str) -> Result<i32, String> {
    let n: i32 = s.parse().map_err(|_| format!("bad {}", s))?;
    Yield(false).await;
    Ok(n * 2)
}

async fn steps(log: &mut Vec<String>) -> usize {
    let _g = Noisy("guard");
    for i in 0..3 {
        log.push(format!("step {}", i));
        Yield(false).await;
    }
    log.len()
}

fn block_on<F: Future>(f: F) -> (F::Output, u32) {
    let mut f = Box::pin(f);
    let mut cx = Context::from_waker(std::task::Waker::noop());
    let mut polls = 0;
    loop {
        polls += 1;
        if let Poll::Ready(v) = f.as_mut().poll(&mut cx) {
            return (v, polls);
        }
    }
}

fn main() {
    let mut acc = Acc { total: 10 };
    println!("{:?}", block_on(acc.add(5)));
    println!("{:?}", block_on(async { acc.add(7).await + acc.add(1).await }));
    println!("{}", acc.total);
    println!("{:?}", block_on(parse("21")));
    println!("{:?}", block_on(parse("x")));
    let mut log = Vec::new();
    println!("{:?}", block_on(steps(&mut log)));
    println!("{:?}", log);
    let s = String::from("moved");
    let fut = async move { format!("{}!", s) };
    println!("{:?}", block_on(fut));
    let n = 3;
    println!("{:?}", block_on(async { n * n }));
}
