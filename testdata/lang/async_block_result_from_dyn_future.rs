// An async block whose `?`s and `Ok(())` tail get their error type from the
// `Pin<&mut dyn Future<Output = Result<(), Box<dyn Error>>>>` it is coerced
// to (tokio::main on `async fn run() -> Result<(), Box<dyn Error>>`).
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

async fn fallible(ok: bool) -> Result<u32, String> {
    if ok { Ok(5) } else { Err("failed".to_string()) }
}

// tokio::main's shape for `async fn run() -> Result<(), Box<dyn Error>>`.
fn run(ok: bool) -> Result<(), Box<dyn std::error::Error>> {
    let body = async {
        let a = fallible(true).await?;
        let b = fallible(ok).await?;
        println!("{}", a + b);
        Ok(())
    };
    let body = std::pin::pin!(body);
    let body: Pin<&mut dyn Future<Output = Result<(), Box<dyn std::error::Error>>>> = body;
    block_on(body)
}

fn main() {
    println!("{:?}", run(true).is_ok());
    match run(false) {
        Ok(()) => println!("ok"),
        Err(e) => println!("err {}", e),
    }
}
