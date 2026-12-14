// `PartialEq::eq(a, b)` is `*a == *b`: the impl is chosen by both operand
// types, so clap's `PartialEq::eq(self.as_str(), other)` with &str operands
// does not take a user `impl PartialEq<OsStr> for str`, which still serves
// `*"help" == OsStr {..}`.
#[derive(Debug, Clone, PartialEq, Eq)]
struct OsStr {
    name: &'static str,
}

impl PartialEq<OsStr> for str {
    fn eq(&self, other: &OsStr) -> bool {
        self == other.name
    }
}

struct Str {
    name: &'static str,
}

impl Str {
    fn as_str(&self) -> &str {
        self.name
    }
}

impl PartialEq<str> for Str {
    fn eq(&self, other: &str) -> bool {
        PartialEq::eq(self.as_str(), other)
    }
}

impl PartialEq<OsStr> for Str {
    fn eq(&self, other: &OsStr) -> bool {
        PartialEq::eq(self.as_str(), other)
    }
}

fn main() {
    let s = Str { name: "help" };
    println!("{} {}", s == *"help", s == *"x");
    println!("{} {}", s == OsStr { name: "help" }, s == OsStr { name: "y" });
    println!("{}", *"help" == OsStr { name: "help" });
}
