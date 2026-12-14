// A user blanket `impl<F: Fn(&str) -> Result<T, E>> TypedValueParser for F`
// with a provided `map` (clap) does not cover iterators: `.map(..)` on one
// stays Iterator::map, so the result types `als.extend(..)`.
use std::borrow::Cow;

trait TypedValueParser {
    type Value;
    fn parse_ref(&self, s: &str) -> Result<Self::Value, String>;
    fn map<T, F: Fn(Self::Value) -> T>(self, func: F) -> Mapped<Self, F>
    where
        Self: Sized,
    {
        Mapped { p: self, f: func }
    }
}

struct Mapped<P, F> {
    p: P,
    f: F,
}

impl<P: TypedValueParser, F: Fn(P::Value) -> T, T> TypedValueParser for Mapped<P, F> {
    type Value = T;
    fn parse_ref(&self, s: &str) -> Result<T, String> {
        self.p.parse_ref(s).map(&self.f)
    }
}

impl<F, T, E: std::fmt::Display> TypedValueParser for F
where
    F: Fn(&str) -> Result<T, E>,
{
    type Value = T;
    fn parse_ref(&self, s: &str) -> Result<T, String> {
        (self)(s).map_err(|e| e.to_string())
    }
}

struct Arg {
    short_aliases: Vec<(char, bool)>,
    aliases: Vec<(String, bool)>,
    default_vals: Vec<String>,
}

fn escape(s: &str) -> Cow<'_, str> {
    if s.contains(' ') {
        Cow::Owned(format!("{:?}", s))
    } else {
        Cow::Borrowed(s)
    }
}

fn spec_vals(a: &Arg) -> String {
    let val_sep = String::from(", ");
    let mut spec_vals = Vec::new();
    let mut als = Vec::new();
    let short_als = a
        .short_aliases
        .iter()
        .filter(|&als| als.1)
        .map(|als| format!("-{}", als.0));
    als.extend(short_als);
    let long_als = a
        .aliases
        .iter()
        .filter(|&als| als.1)
        .map(|als| format!("--{}", als.0));
    als.extend(long_als);
    if !als.is_empty() {
        let als = als.join(&val_sep);
        spec_vals.push(format!("[aliases: {als}]"));
    }
    let prefix = String::from(" ");
    let mut out = String::new();
    for (i, s) in spec_vals.iter().enumerate() {
        if i == 0 {
            out.push_str(&prefix);
        }
        out.push_str(s);
    }
    out
}

fn main() {
    let a = Arg {
        short_aliases: vec![('x', true), ('y', false)],
        aliases: vec![("ex".into(), true), ("hidden".into(), false), ("why".into(), true)],
        default_vals: vec!["a b".into(), "c".into()],
    };
    println!("{:?}", spec_vals(&a));
    let b = Arg { short_aliases: vec![], aliases: vec![], default_vals: vec![] };
    println!("{:?}", spec_vals(&b));
    let p = (|s: &str| s.parse::<u8>()).map(|n| n as u32 * 2);
    println!("{:?} {}", p.parse_ref("21"), p.parse_ref("x").is_err());
}
