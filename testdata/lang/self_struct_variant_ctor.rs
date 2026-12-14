// `Self::Add { a, b }` builds a struct variant inside the enum's impl
// (clap's derived Subcommand::from_arg_matches), next to `Self::Quit` and
// `Self::Add { a, .. }` patterns.
#[derive(Debug)]
enum Cmd {
    Add { a: i32, b: i32 },
    Greet { name: String },
    Quit,
}

impl Cmd {
    fn parse(words: &[&str]) -> Option<Self> {
        match words {
            ["add", a, b] => Some(Self::Add { a: a.parse().ok()?, b: b.parse().ok()? }),
            ["greet", n] => Some(Self::Greet { name: n.to_string() }),
            ["quit"] => Some(Self::Quit),
            _ => None,
        }
    }
    fn update(&mut self, words: &[&str]) {
        if let Self::Add { a, .. } = self {
            if let Some(x) = words.first().and_then(|w| w.parse::<i32>().ok()) {
                *a = x;
            }
        }
        match self {
            Self::Greet { name } => name.push('!'),
            Self::Add { b, .. } => *b += 1,
            Self::Quit => {}
        }
    }
}

fn main() {
    let mut c = Cmd::parse(&["add", "2", "40"]).unwrap();
    println!("{:?}", c);
    c.update(&["7"]);
    println!("{:?}", c);
    let mut g = Cmd::parse(&["greet", "rust"]).unwrap();
    g.update(&[]);
    println!("{:?} {:?} {:?}", g, Cmd::parse(&["quit"]), Cmd::parse(&["x"]));
}
