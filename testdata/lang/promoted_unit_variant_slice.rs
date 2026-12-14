// `&[Self::Fast, Self::Slow]` returned as `&'a [Self]` (clap's derived
// ValueEnum::value_variants): the array of unit variants is promoted to a
// static, not a dangling local.
#[derive(Debug, Clone, Copy)]
enum Mode {
    Fast,
    Slow,
}

#[derive(Debug, Clone)]
struct Pv(&'static str);

trait ValueEnum: Sized + Clone {
    fn value_variants<'a>() -> &'a [Self];
    fn to_possible_value<'a>(&self) -> ::std::option::Option<Pv>;
}

#[allow(unreachable_patterns)]
impl ValueEnum for Mode {
    fn value_variants<'a>() -> &'a [Self] {
        &[Self::Fast, Self::Slow]
    }
    fn to_possible_value<'a>(&self) -> ::std::option::Option<Pv> {
        match self {
            Self::Fast => Some({ Pv("fast") }),
            Self::Slow => Some({ Pv("slow") }),
            _ => None,
        }
    }
}

fn find<E: ValueEnum>(name: &str) -> Option<E> {
    E::value_variants()
        .iter()
        .find(|v| v.to_possible_value().expect("has value").0 == name)
        .cloned()
}

fn main() {
    println!("{:?}", Mode::Slow.to_possible_value());
    println!("{:?}", Mode::value_variants().iter().map(|v| v.to_possible_value()).collect::<Vec<_>>());
    println!("{:?} {:?}", find::<Mode>("slow"), find::<Mode>("x"));
}
