// clap's `long_help(None)` / `help("..")` for `impl IntoResettable<StyledStr>`:
// the None takes `Option<&'static str>` from the only impl an Option matches,
// and a str literal reaches the blanket `impl<I: Into<StyledStr>>`.
#[derive(Debug, Clone, Default)]
pub struct StyledStr(String);

impl From<&'static str> for StyledStr {
    fn from(s: &'static str) -> Self {
        StyledStr(s.to_string())
    }
}

impl From<String> for StyledStr {
    fn from(s: String) -> Self {
        StyledStr(s)
    }
}

#[derive(Debug)]
pub enum Resettable<T> {
    Value(T),
    Reset,
}

pub trait IntoResettable<T> {
    fn into_resettable(self) -> Resettable<T>;
}

impl IntoResettable<StyledStr> for Option<&'static str> {
    fn into_resettable(self) -> Resettable<StyledStr> {
        match self {
            Some(s) => Resettable::Value(s.into()),
            None => Resettable::Reset,
        }
    }
}

impl<I: Into<StyledStr>> IntoResettable<StyledStr> for I {
    fn into_resettable(self) -> Resettable<StyledStr> {
        Resettable::Value(self.into())
    }
}

#[derive(Debug, Default)]
struct Arg {
    help: Option<StyledStr>,
    long_help: Option<StyledStr>,
}

impl Arg {
    fn help(mut self, h: impl IntoResettable<StyledStr>) -> Self {
        self.help = match h.into_resettable() {
            Resettable::Value(v) => Some(v),
            Resettable::Reset => None,
        };
        self
    }
    fn long_help(mut self, h: impl IntoResettable<StyledStr>) -> Self {
        self.long_help = match h.into_resettable() {
            Resettable::Value(v) => Some(v),
            Resettable::Reset => None,
        };
        self
    }
}

fn main() {
    let a = Arg::default().help("Input files").long_help(None);
    println!("{:?}", a);
    let b = Arg::default().help(String::from("x")).long_help(Some("long"));
    println!("{:?}", b);
}
