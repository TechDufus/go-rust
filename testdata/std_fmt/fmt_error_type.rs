// fmt::Error is a real unit struct: Display is std's message, Debug is
// `Error`, through a transparent delegating enum, Result, Box<dyn Error>,
// equality and Default.
use std::fmt;
#[derive(Debug)]
enum E {
    Fmt(fmt::Error),
}
impl fmt::Display for E {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        match self {
            E::Fmt(e) => fmt::Display::fmt(e, f),
        }
    }
}
impl From<fmt::Error> for E {
    fn from(e: fmt::Error) -> E {
        E::Fmt(e)
    }
}
fn main() {
    println!("{}", E::from(fmt::Error));
    println!("{:?}", E::Fmt(fmt::Error));
    let e = fmt::Error;
    println!("[{}] [{:?}] [{:>8}]", e, e, fmt::Error);
    let r: fmt::Result = Err(fmt::Error::default());
    println!("{:?}", r);
    let b: Box<dyn std::error::Error> = Box::new(fmt::Error);
    println!("{} {:?}", b, b);
    println!("{}", fmt::Error == fmt::Error::default());
}
