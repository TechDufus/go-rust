// std::task::ready! through its import: Ready yields the value, Pending
// returns Poll::Pending from the enclosing fn (tokio's coop budget).
use std::cell::Cell;
use std::task::{ready, Context, Poll, Waker};

#[derive(Debug)]
struct RestoreOnPending(Cell<u8>);

impl RestoreOnPending {
    fn made_progress(&self) {
        self.0.set(self.0.get() + 1);
    }
}

fn poll_proceed(n: u8) -> Poll<RestoreOnPending> {
    if n == 0 { Poll::Pending } else { Poll::Ready(RestoreOnPending(Cell::new(n))) }
}

fn recv(n: u8, _cx: &mut Context<'_>) -> Poll<Option<u8>> {
    let coop = ready!(poll_proceed(n));
    let f = || {
        coop.made_progress();
        coop.0.get()
    };
    Poll::Ready(Some(f()))
}

fn main() {
    let mut cx = Context::from_waker(Waker::noop());
    println!("{:?} {:?}", recv(0, &mut cx), recv(3, &mut cx));
}
