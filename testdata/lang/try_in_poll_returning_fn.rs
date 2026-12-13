// `r?` in a fn returning `Poll<Result<T, E>>` returns `Ready(Err(From::from(e)))`,
// and in `Poll<Option<Result<..>>>` `Ready(Some(Err(e)))` (tokio's Acquire::poll).
use std::task::Poll;

#[derive(Debug)]
struct AcquireError(u8);

#[derive(Debug)]
struct Wrapped(String);

impl From<AcquireError> for Wrapped {
    fn from(e: AcquireError) -> Wrapped {
        Wrapped(format!("wrapped {}", e.0))
    }
}

fn poll_acquire(n: u32) -> Poll<Result<u32, AcquireError>> {
    match n {
        0 => Poll::Pending,
        1 => Poll::Ready(Err(AcquireError(9))),
        _ => Poll::Ready(Ok(n * 2)),
    }
}

fn poll(n: u32) -> Poll<Result<(), AcquireError>> {
    match poll_acquire(n) {
        Poll::Pending => Poll::Pending,
        Poll::Ready(r) => {
            let v = r?;
            println!("got {}", v);
            Poll::Ready(Ok(()))
        }
    }
}

fn poll_conv(n: u32) -> Poll<Result<u32, Wrapped>> {
    if let Poll::Ready(r) = poll_acquire(n) {
        return Poll::Ready(Ok(r? + 1));
    }
    Poll::Pending
}

fn poll_next(n: u32) -> Poll<Option<Result<u32, AcquireError>>> {
    let v = match poll_acquire(n) {
        Poll::Ready(r) => r?,
        Poll::Pending => return Poll::Ready(None),
    };
    Poll::Ready(Some(Ok(v)))
}

fn main() {
    for n in 0..3 {
        println!("{:?} {:?} {:?}", poll(n), poll_conv(n), poll_next(n));
    }
}
