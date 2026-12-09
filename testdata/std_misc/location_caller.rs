// std::panic::Location::caller() outside #[track_caller]: the line and
// column of the call to caller() (log's __private_api::loc).
use std::panic::Location;

fn here() -> &'static Location<'static> {
    Location::caller()
}

fn main() {
    let l = Location::caller();
    println!("{} {}", l.line(), l.column());
    let h = here();
    println!("{} {} {}", h.line(), h.column(), h.file().ends_with(".rs"));
}
