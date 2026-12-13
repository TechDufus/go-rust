// RawWaker / RawWakerVTable wakers driving a tiny executor (stored wakers,
// will_wake, clone, wake), Waker::from(Arc<impl Wake>) and Waker::noop().
use std::cell::RefCell;
use std::collections::VecDeque;
use std::future::Future;
use std::pin::Pin;
use std::rc::Rc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};
use std::task::{Context, Poll, RawWaker, RawWakerVTable, Wake, Waker};

// A minimal executor: wakers push the task id onto a run queue.
static WOKEN: AtomicUsize = AtomicUsize::new(0);

thread_local! {
    static QUEUE: RefCell<VecDeque<usize>> = RefCell::new(VecDeque::new());
}

unsafe fn vt_clone(p: *const ()) -> RawWaker {
    RawWaker::new(p, &VTABLE)
}
unsafe fn vt_wake(p: *const ()) {
    WOKEN.fetch_add(1, Ordering::SeqCst);
    QUEUE.with(|q| q.borrow_mut().push_back(p as usize));
}
unsafe fn vt_wake_by_ref(p: *const ()) {
    unsafe { vt_wake(p) }
}
unsafe fn vt_drop(_p: *const ()) {}
static VTABLE: RawWakerVTable = RawWakerVTable::new(vt_clone, vt_wake, vt_wake_by_ref, vt_drop);

fn task_waker(id: usize) -> Waker {
    unsafe { Waker::from_raw(RawWaker::new(id as *const (), &VTABLE)) }
}

// Ready only after being woken through a stored waker.
struct Gate {
    shared: Rc<RefCell<(bool, Option<Waker>)>>,
}
impl Future for Gate {
    type Output = &'static str;
    fn poll(self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<&'static str> {
        let mut s = self.shared.borrow_mut();
        if s.0 {
            Poll::Ready("open")
        } else {
            let keep = match &s.1 {
                Some(w) => w.will_wake(cx.waker()),
                None => false,
            };
            if !keep {
                s.1 = Some(cx.waker().clone());
            }
            Poll::Pending
        }
    }
}

struct Flag(Mutex<u32>);
impl Wake for Flag {
    fn wake(self: Arc<Self>) {
        *self.0.lock().unwrap() += 10;
    }
    fn wake_by_ref(self: &Arc<Self>) {
        *self.0.lock().unwrap() += 1;
    }
}

fn main() {
    let shared = Rc::new(RefCell::new((false, None)));
    let mut tasks: Vec<Pin<Box<dyn Future<Output = &'static str>>>> = vec![
        Box::pin(Gate { shared: shared.clone() }),
        Box::pin(async { "async ready" }),
    ];
    QUEUE.with(|q| q.borrow_mut().extend([0usize, 1]));
    let mut polls = 0;
    let mut done = Vec::new();
    while let Some(id) = QUEUE.with(|q| q.borrow_mut().pop_front()) {
        polls += 1;
        let w = task_waker(id);
        let mut cx = Context::from_waker(&w);
        match tasks[id].as_mut().poll(&mut cx) {
            Poll::Ready(v) => done.push((id, v)),
            Poll::Pending => {
                if id == 0 && polls < 5 {
                    // Someone opens the gate and wakes the stored waker.
                    let w = shared.borrow_mut().1.take();
                    shared.borrow_mut().0 = true;
                    if let Some(w) = w {
                        w.wake();
                    }
                }
            }
        }
    }
    println!("{:?} polls={} woken={}", done, polls, WOKEN.load(Ordering::SeqCst));

    let flag = Arc::new(Flag(Mutex::new(0)));
    let w: Waker = Waker::from(flag.clone());
    let w2 = w.clone();
    w.wake_by_ref();
    w2.wake();
    w.wake();
    println!("flag={} strong={}", *flag.0.lock().unwrap(), Arc::strong_count(&flag));
    let n = Waker::noop();
    n.wake_by_ref();
    println!("noop will_wake self={}", n.will_wake(Waker::noop()));
}
