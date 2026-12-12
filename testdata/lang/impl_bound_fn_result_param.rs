// `StackJob::new(f, latch)` in `impl<L, F, R> StackJob<L, F, R> where
// F: FnOnce(bool) -> R` (rayon-core): R is the closure's result type.
use std::cell::UnsafeCell;

struct StackJob<L, F, R>
where
    F: FnOnce(bool) -> R,
{
    latch: L,
    func: UnsafeCell<Option<F>>,
    result: UnsafeCell<Option<R>>,
}

impl<L, F, R> StackJob<L, F, R>
where
    F: FnOnce(bool) -> R,
{
    fn new(func: F, latch: L) -> StackJob<L, F, R> {
        StackJob { latch, func: UnsafeCell::new(Some(func)), result: UnsafeCell::new(None) }
    }
    fn run_inline(self, stolen: bool) -> R {
        self.func.into_inner().unwrap()(stolen)
    }
    fn into_result(self) -> R {
        let _ = self.latch;
        self.result.into_inner().unwrap_or_else(|| panic!("none"))
    }
}

fn call_b<R>(f: impl FnOnce(u8) -> R) -> impl FnOnce(bool) -> R {
    move |m| f(m as u8)
}

fn join<RB>(oper_b: impl FnOnce(u8) -> RB, first: bool) -> (i32, RB) {
    let job_b = StackJob::new(call_b(oper_b), 7u32);
    if first {
        let result_b = job_b.run_inline(true);
        return (1, result_b);
    }
    (2, job_b.into_result())
}

fn main() {
    let (a, b) = join(|n| if n == 1 { "two" } else { "x" }, true);
    println!("{} {}", a, b);
}
