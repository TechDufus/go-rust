use std::panic::Location;
#[track_caller]
fn here() -> u32 {
    Location::caller().line()
}
fn main() {
    let f = here;
    println!("{}", f());
    let g: fn() -> u32 = here;
    println!("{}", g());
    println!("{:?}", [1].iter().map(|_| here()).collect::<Vec<_>>());
}
