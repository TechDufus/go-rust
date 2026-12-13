// async fns and blocks suspend at a pending `.await` and resume on the next
// poll: the poll counts match rustc's state machines (async fn, `impl Future`
// return, nested awaits, an async block inside an async fn).
use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll};

struct Countdown(u32);
impl Future for Countdown {
    type Output = u32;
    fn poll(mut self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<u32> {
        if self.0 == 0 {
            Poll::Ready(42)
        } else {
            self.0 -= 1;
            Poll::Pending
        }
    }
}

fn make() -> impl Future<Output = i32> {
    std::future::ready(7)
}

async fn a1() -> i32 {
    std::future::ready(5).await
}
async fn a2() -> i32 {
    make().await
}
async fn a3(n: u32) -> u32 {
    let x = Countdown(n).await;
    x + n
}
async fn a4() -> String {
    let v = a3(2).await;
    let w = async { v * 2 }.await;
    format!("{} {}", v, w)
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
    println!("{:?}", block_on(a1()));
    println!("{:?}", block_on(a2()));
    println!("{:?}", block_on(a3(3)));
    println!("{:?}", block_on(a4()));
    println!("{:?}", block_on(make()));
    println!("{:?}", block_on(Countdown(1)));
}
