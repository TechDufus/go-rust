// `Error::conflict(..)` on `struct Error<F = Rich>` inside
// `opt.map(|a| Err(..)).unwrap_or(Ok(()))` returned as Result<(), Error>
// (clap's validate_exclusive): F comes from the return type.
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

type ClapResult<T, E = Error> = Result<T, E>;

fn validate(args: &[(&str, bool)]) -> ClapResult<()> {
    let count = args.iter().filter(|(_, m)| *m).count();
    if count <= 1 {
        return Ok(());
    }
    args.iter()
        .filter(|(_, m)| *m)
        .find_map(|(id, _)| if id.starts_with('x') { Some(*id) } else { None })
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
