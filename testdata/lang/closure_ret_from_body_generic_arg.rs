// An unannotated closure called in one branch and passed to
// `impl FnOnce() -> R` in the other (tokio's time::timeout::poll_delay): its
// result is its body's type, not the generic's still-open R.
use std::task::Poll;

#[derive(Debug)]
struct Elapsed(());

impl Elapsed {
    fn new() -> Self {
        Elapsed(())
    }
}

fn with_unconstrained<R>(f: impl FnOnce() -> R) -> R {
    f()
}

fn sleep_poll(n: &mut u32) -> Poll<()> {
    *n += 1;
    if *n > 1 { Poll::Ready(()) } else { Poll::Pending }
}

// tokio's time::timeout::poll_delay.
fn poll_delay(had_budget_before: bool, delay: &mut u32, has_budget_now: bool) -> Poll<Elapsed> {
    let delay_poll = move || match sleep_poll({ let d = delay; d }) {
        Poll::Ready(()) => Poll::Ready(Elapsed::new()),
        Poll::Pending => Poll::Pending,
    };
    if let (true, false) = (had_budget_before, has_budget_now) {
        with_unconstrained(delay_poll)
    } else {
        delay_poll()
    }
}

fn main() {
    let mut d = 0;
    println!("{:?}", poll_delay(true, &mut d, true));
    println!("{:?}", poll_delay(true, &mut d, false));
    println!("{:?}", poll_delay(false, &mut d, false));
}
