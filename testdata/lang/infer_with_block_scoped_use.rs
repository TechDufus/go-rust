// A binding typed only by a later use (`channel()` whose T comes from
// `otx.send("done")` in a nested async block) in a fn whose body also has a
// block-scoped `use` of a name the module does not know (tokio::main's
// expansion imports `Builder` in its last block).
use std::cell::RefCell;
use std::future::Future;
use std::pin::Pin;
use std::sync::Arc;
use std::task::{Context, Poll, Waker};

struct Inner<T> {
    value: RefCell<Option<T>>,
}

struct Sender<T> {
    inner: Option<Arc<Inner<T>>>,
}

struct Receiver<T> {
    inner: Option<Arc<Inner<T>>>,
}

fn channel<T>() -> (Sender<T>, Receiver<T>) {
    let inner = Arc::new(Inner { value: RefCell::new(None) });
    let tx = Sender { inner: Some(inner.clone()) };
    let rx = Receiver { inner: Some(inner) };
    (tx, rx)
}

impl<T> Sender<T> {
    fn send(self, t: T) -> Result<(), T> {
        match &self.inner {
            Some(i) => {
                *i.value.borrow_mut() = Some(t);
                Ok(())
            }
            None => Err(t),
        }
    }
}

#[derive(Debug)]
struct RecvError;

impl<T> Future for Receiver<T> {
    type Output = Result<T, RecvError>;
    fn poll(self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<Self::Output> {
        let me = self.get_mut();
        match me.inner.as_ref().and_then(|i| i.value.borrow_mut().take()) {
            Some(v) => Poll::Ready(Ok(v)),
            None => Poll::Ready(Err(RecvError)),
        }
    }
}

fn spawn<F: Future + 'static>(f: F) -> F::Output {
    block_on(f)
}

fn block_on<F: Future>(f: F) -> F::Output {
    let mut f = Box::pin(f);
    let mut cx = Context::from_waker(Waker::noop());
    loop {
        if let Poll::Ready(v) = f.as_mut().poll(&mut cx) {
            return v;
        }
    }
}

fn main() {
    let body = async {
        let (otx, orx) = channel();
        spawn(async move { otx.send("done").unwrap() });
        println!("{}", orx.await.unwrap());
    };
    #[allow(clippy::needless_return)]
    {
        use std::collections::BTreeMap as Unused;
        let _m: Unused<u8, u8> = Unused::new();
        return block_on(body);
    }
}
