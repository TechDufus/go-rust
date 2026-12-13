// A generic fn taking `Pin<&mut F>` (tokio's CoreGuard::block_on): F is
// inferred through the Pin from the argument, and the pinned reference is
// captured by nested closures that poll it.
use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll, Waker};

struct Count(u32);
impl Future for Count {
    type Output = u32;
    fn poll(mut self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<u32> {
        if self.0 == 0 {
            Poll::Ready(7)
        } else {
            self.0 -= 1;
            Poll::Pending
        }
    }
}

fn budget<R>(f: impl FnOnce() -> R) -> R {
    f()
}

fn enter<R>(n: u32, f: impl FnOnce() -> R) -> (u32, R) {
    (n + 1, f())
}

fn outer<R>(f: impl FnOnce(u32) -> R) -> R {
    f(0)
}

fn block_on<F: Future>(mut future: Pin<&mut F>) -> F::Output {
    outer(|mut core| {
        let mut cx = Context::from_waker(Waker::noop());
        loop {
            let (c, res) = enter(core, || budget(|| future.as_mut().poll(&mut cx)));
            core = c;
            if let Poll::Ready(v) = res {
                println!("polls={}", core);
                return v;
            }
        }
    })
}

fn main() {
    let mut f = Count(3);
    println!("{}", block_on(Pin::new(&mut f)));
}
