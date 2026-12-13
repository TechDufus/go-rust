// tokio::main's shape: `let body = async {..}` coerced to
// `Pin<&mut dyn Future<Output = u64>>` fixes the block's output (a literal
// total += awaited u64s), and Pin<&mut dyn Future>::as_mut is the pointer.
use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll, Waker};

fn block_on<F: Future + ?Sized>(mut f: Pin<&mut F>) -> F::Output {
    let mut cx = Context::from_waker(Waker::noop());
    loop {
        if let Poll::Ready(v) = f.as_mut().poll(&mut cx) {
            return v;
        }
    }
}

struct Handle<T>(Option<T>);

impl<T: Unpin> Future for Handle<T> {
    type Output = Result<T, String>;
    fn poll(mut self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<Self::Output> {
        Poll::Ready(self.0.take().ok_or_else(|| "taken".to_string()))
    }
}

fn spawn<F: Future>(f: F) -> Handle<F::Output>
where
    F::Output: Unpin,
{
    let mut f = std::pin::pin!(f);
    Handle(Some(block_on(f.as_mut())))
}

// The shape tokio::main gives `async fn compute(n: u64) -> u64`.
fn compute(n: u64) -> u64 {
    let body = async {
        let mut handles = Vec::new();
        for i in 0..n {
            handles.push(spawn(async move { i * i }));
        }
        let mut total = 0;
        for h in handles {
            total += h.await.unwrap();
        }
        total
    };
    let body = std::pin::pin!(body);
    let body: Pin<&mut dyn Future<Output = u64>> = body;
    block_on(body)
}

fn main() {
    println!("{}", compute(10));
    println!("{}", compute(1 << 12) % 1000);
}
