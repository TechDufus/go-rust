// As default_generic_fixed_by_closure_return, with the Option produced by
// find_map on a user Iterator (clap's ArgMatcher::args()).
use std::marker::PhantomData;

trait Formatter {
    fn tag() -> &'static str;
}

struct Rich;
impl Formatter for Rich {
    fn tag() -> &'static str {
        "rich"
    }
}

struct Plain;
impl Formatter for Plain {
    fn tag() -> &'static str {
        "plain"
    }
}

type DefaultFormatter = Rich;

struct Error<F: Formatter = DefaultFormatter> {
    msg: String,
    _f: PhantomData<F>,
}

impl<F: Formatter> Error<F> {
    fn conflict(arg: String) -> Self {
        Error { msg: format!("conflict: {arg}"), _f: PhantomData }
    }
    fn show(&self) -> String {
        format!("[{}] {}", F::tag(), self.msg)
    }
}

struct Args<'a> {
    v: &'a [(&'a str, bool)],
    i: usize,
}

impl<'a> Iterator for Args<'a> {
    type Item = (&'a str, &'a bool);
    fn next(&mut self) -> Option<Self::Item> {
        let r = self.v.get(self.i).map(|(a, b)| (*a, b));
        self.i += 1;
        r
    }
}

fn args<'a>(v: &'a [(&'a str, bool)]) -> Args<'a> {
    Args { v, i: 0 }
}

type ClapResult<T, E = Error> = Result<T, E>;

fn validate(args_: &[(&str, bool)]) -> ClapResult<()> {
    let count = args_.iter().filter(|(_, m)| *m).count();
    if count <= 1 {
        return Ok(());
    }
    args(args_)
        .filter(|(_, m)| **m)
        .find_map(|(id, _)| if id.starts_with('x') { Some(id) } else { None })
        .map(|arg| Err(Error::conflict(arg.to_string())))
        .unwrap_or(Ok(()))
}

fn main() {
    for args in [vec![("a", true)], vec![("a", true), ("xb", true)], vec![("a", true), ("b", true)]] {
        match validate(&args) {
            Ok(()) => println!("ok"),
            Err(e) => println!("{}", e.show()),
        }
    }
    let p: Error<Plain> = Error::conflict("p".into());
    println!("{}", p.show());
}
