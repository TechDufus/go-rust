// std::backtrace without RUST_BACKTRACE: capture() is disabled; Display and
// Debug of a disabled backtrace (anyhow re-exports Backtrace).
use std::backtrace::{Backtrace, BacktraceStatus};

fn main() {
    let b = Backtrace::capture();
    println!("{:?} {} {:?}", b.status(), b, b);
    let d = Backtrace::disabled();
    println!("{} {:?} {}", d, d, d.status() == BacktraceStatus::Disabled);
}
