// A hand-written pin projection (pin-project-lite's expansion shape): Pin<P>
// fields through a re-exported Pin, get_unchecked_mut, as_mut on Pin<Box<T>>
// and set, with a generic enum boxed by Box::pin.
use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll, Waker};

mod private {
    pub use core::pin::Pin;
}

enum State<Fut> {
    Waiting { fut: Fut, polls: u32 },
    Done,
}

enum StateProj<'pin, Fut>
where
    State<Fut>: 'pin,
{
    Waiting { fut: private::Pin<&'pin mut (Fut)>, polls: &'pin mut (u32) },
    Done,
}

impl<Fut> State<Fut> {
    fn project<'pin>(self: Pin<&'pin mut Self>) -> StateProj<'pin, Fut> {
        unsafe {
            match self.get_unchecked_mut() {
                Self::Waiting { fut, polls } => StateProj::Waiting { fut: Pin::new_unchecked(fut), polls },
                Self::Done => StateProj::Done,
            }
        }
    }
}

struct YieldOnce(bool);
impl Future for YieldOnce {
    type Output = u32;
    fn poll(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<u32> {
        if self.0 {
            Poll::Ready(7)
        } else {
            self.0 = true;
            cx.waker().wake_by_ref();
            Poll::Pending
        }
    }
}

fn main() {
    let mut st = Box::pin(State::Waiting { fut: YieldOnce(false), polls: 0 });
    let mut cx = Context::from_waker(Waker::noop());
    for _ in 0..3 {
        match st.as_mut().project() {
            StateProj::Waiting { fut, polls } => {
                *polls += 1;
                println!("polling #{} -> {:?}", polls, fut.poll(&mut cx));
            }
            StateProj::Done => println!("done"),
        }
    }
    st.set(State::Done);
    if let State::Done = *st {
        println!("now done");
    }
}
