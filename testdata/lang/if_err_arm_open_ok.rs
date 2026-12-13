// An `Err(..)` arm leaves Ok open, so it does not type the other arm
// (tokio-macros: `if bad { Err(e) } else { P::parse.parse2(a).and_then(build) }`).
#[derive(Debug)]
struct Error(String);

struct Stream<'a>(&'a str);

trait Parser: Sized {
    type Output;
    fn parse2(self, s: &str) -> Result<Self::Output, Error>;
}

impl<F, T> Parser for F
where
    F: FnOnce(&mut Stream) -> Result<T, Error>,
{
    type Output = T;
    fn parse2(self, s: &str) -> Result<T, Error> {
        let mut st = Stream(s);
        self(&mut st)
    }
}

struct Args(Vec<String>);

impl Args {
    fn parse_terminated(s: &mut Stream) -> Result<Args, Error> {
        if s.0.is_empty() {
            return Err(Error("no args".into()));
        }
        Ok(Args(s.0.split(',').map(|x| x.to_string()).collect()))
    }
}

#[derive(Debug)]
struct Config {
    flavor: String,
    workers: usize,
}

fn build(args: Args, multi: bool) -> Result<Config, Error> {
    Ok(Config { flavor: if multi { "multi".into() } else { "current".into() }, workers: args.0.len() })
}

fn main_like(args: &str, named_main: bool, has_inputs: bool, multi: bool) -> String {
    let config = if named_main && has_inputs {
        let msg = "the main function cannot accept arguments";
        Err(Error(msg.to_string()))
    } else {
        Args::parse_terminated.parse2(args).and_then(|args| build(args, multi))
    };
    match config {
        Ok(c) => format!("{:?}", c),
        Err(e) => format!("error {:?}", e),
    }
}

fn main() {
    println!("{}", main_like("a,b", true, false, true));
    println!("{}", main_like("a", true, true, false));
    println!("{}", main_like("", false, false, false));
}
