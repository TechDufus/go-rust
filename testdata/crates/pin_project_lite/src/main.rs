use pin_project_lite::pin_project;
use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll, Waker};

pin_project! {
    struct Map<Fut, F> {
        #[pin]
        future: Fut,
        f: Option<F>,
    }
}

impl<Fut: Future, F: FnOnce(Fut::Output) -> T, T> Future for Map<Fut, F> {
    type Output = T;
    fn poll(self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<T> {
        let this = self.project();
        match this.future.poll(cx) {
            Poll::Ready(v) => Poll::Ready((this.f.take().expect("polled after completion"))(v)),
            Poll::Pending => Poll::Pending,
        }
    }
}

pin_project! {
    #[project = StateProj]
    #[project_ref = StateRef]
    enum State<Fut> {
        Waiting { #[pin] fut: Fut, polls: u32 },
        Done,
    }
}

pin_project! {
    #[derive(Debug)]
    struct Guard {
        #[pin]
        inner: u32,
        name: &'static str,
    }
    impl PinnedDrop for Guard {
        fn drop(this: Pin<&mut Self>) {
            println!("dropping {} {}", this.name, this.inner);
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

fn run<F: Future>(fut: F) -> (F::Output, u32) {
    let mut fut = Box::pin(fut);
    let mut cx = Context::from_waker(Waker::noop());
    let mut polls = 0;
    loop {
        polls += 1;
        if let Poll::Ready(v) = fut.as_mut().poll(&mut cx) {
            return (v, polls);
        }
    }
}

fn main() {
    let m = Map { future: YieldOnce(false), f: Some(|x: u32| x * 6) };
    println!("{:?}", run(m));
    let m = Map { future: async { "ready".len() }, f: Some(|n: usize| format!("len={}", n)) };
    println!("{:?}", run(m));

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
        if let StateRef::Waiting { polls, .. } = st.as_ref().project_ref() {
            println!("polls={}", polls);
        }
    }
    st.set(State::Done);
    if let StateRef::Done = st.as_ref().project_ref() {
        println!("now done");
    }
    let g = Box::pin(Guard { inner: 3, name: "g" });
    println!("{:?}", g);
    drop(g);
    println!("end");
}
