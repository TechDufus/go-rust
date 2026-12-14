// Several `IntoResettable<X>` impls for `Option<&'static str>` (clap): the
// APIT obligation's trait argument selects the impl that types `None`, and a
// wanted `Resettable<Name>` selects the impl a method call runs.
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

#[derive(Debug)]
pub struct Name(&'static str);
impl IntoResettable<Name> for Option<&'static str> {
    fn into_resettable(self) -> Resettable<Name> {
        match self {
            Some(s) => Resettable::Value(Name(s)),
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
    let n: Resettable<Name> = Some("n").into_resettable();
    if let Resettable::Value(v) = n { println!("{:?}", v); }
}
