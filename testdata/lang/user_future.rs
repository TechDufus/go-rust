use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll};

struct Countdown(u32);

impl Future for Countdown {
    type Output = &'static str;
    fn poll(mut self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<&'static str> {
        if self.0 == 0 {
            Poll::Ready("liftoff")
        } else {
            self.0 -= 1;
            Poll::Pending
        }
    }
}

fn make() -> impl Future<Output = i32> {
    std::future::ready(7)
}

async fn run() -> (i32, &'static str) {
    let a = make().await;
    let b = Countdown(3).await;
    (a, b)
}

fn main() {
    let mut fut = Box::pin(run());
    let waker = std::task::Waker::noop();
    let mut cx = Context::from_waker(waker);
    loop {
        if let Poll::Ready(v) = fut.as_mut().poll(&mut cx) {
            println!("{:?}", v);
            break;
        }
    }
}
