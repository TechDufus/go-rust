// tokio's select! shape: a poll_fn closure returning `Ready(Out::_0(v))`,
// `Ready(Out::_1(()))` and a tail `Ready(Out::Disabled)`, each building Out
// with only some arguments known; all are the final Out<i32, ()>.
use std::future::{poll_fn, Future};
use std::pin::Pin;
use std::task::{Context, Poll, Waker};

mod util {
    #[derive(Debug)]
    pub(super) enum Out<_0, _1> {
        _0(_0),
        _1(_1),
        Disabled,
    }
}

fn block_on<F: Future>(f: F) -> F::Output {
    let mut f = std::pin::pin!(f);
    let mut cx = Context::from_waker(Waker::noop());
    loop {
        if let Poll::Ready(v) = f.as_mut().poll(&mut cx) {
            return v;
        }
    }
}

async fn run(first: bool) -> String {
    let mut disabled: u8 = if first { 0b10 } else { 0b01 };
    let mut futures = (async { 7 }, async {});
    let futures = &mut futures;
    let output = poll_fn(|cx| {
        if disabled == 0b11 {
            return Poll::Pending;
        }
        let mut is_pending = false;
        for branch in 0..2u32 {
            match branch {
                0 => {
                    if disabled & 1 != 0 {
                        continue;
                    }
                    let (fut, ..) = &mut *futures;
                    let fut = unsafe { Pin::new_unchecked(fut) };
                    let out = match Future::poll(fut, cx) {
                        Poll::Ready(out) => out,
                        Poll::Pending => {
                            is_pending = true;
                            continue;
                        }
                    };
                    disabled |= 1;
                    return Poll::Ready(util::Out::_0(out));
                }
                1 => {
                    if disabled & 2 != 0 {
                        continue;
                    }
                    let (_, fut, ..) = &mut *futures;
                    let fut = unsafe { Pin::new_unchecked(fut) };
                    let out = match Future::poll(fut, cx) {
                        Poll::Ready(out) => out,
                        Poll::Pending => {
                            is_pending = true;
                            continue;
                        }
                    };
                    disabled |= 2;
                    return Poll::Ready(util::Out::_1(out));
                }
                _ => unreachable!(),
            }
        }
        if is_pending {
            Poll::Pending
        } else {
            Poll::Ready(util::Out::Disabled)
        }
    })
    .await;
    match output {
        util::Out::_0(v) => format!("first {}", v),
        util::Out::_1(()) => "second".to_string(),
        util::Out::Disabled => "disabled".to_string(),
    }
}

fn main() {
    println!("{}", block_on(run(true)));
    println!("{}", block_on(run(false)));
}
