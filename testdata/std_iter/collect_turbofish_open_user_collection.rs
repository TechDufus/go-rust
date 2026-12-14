// `collect::<FlatSet<_>>()` into a user FromIterator type whose `_` only the
// items fix (clap's custom help headings): the impl's self type under them;
// then its by-value `IntoIterator` (vec::IntoIter) in `for` and `Vec::extend`.
#[derive(Clone, Debug, PartialEq, Eq)]
struct FlatSet<T> {
    inner: Vec<T>,
}

impl<T> Default for FlatSet<T> {
    fn default() -> Self {
        FlatSet { inner: Vec::new() }
    }
}

impl<T: PartialEq + Eq> FlatSet<T> {
    fn new() -> Self {
        Default::default()
    }
    fn insert(&mut self, value: T) -> bool {
        for existing in &self.inner {
            if *existing == value {
                return false;
            }
        }
        self.inner.push(value);
        true
    }
}

impl<T: PartialEq + Eq> FromIterator<T> for FlatSet<T> {
    fn from_iter<I: IntoIterator<Item = T>>(iter: I) -> Self {
        let mut set = Self::new();
        for value in iter {
            set.insert(value);
        }
        set
    }
}

impl<T: PartialEq + Eq> FlatSet<T> {
    fn iter(&self) -> std::slice::Iter<'_, T> {
        self.inner.iter()
    }
}

impl<T: PartialEq + Eq> IntoIterator for FlatSet<T> {
    type Item = T;
    type IntoIter = std::vec::IntoIter<T>;

    fn into_iter(self) -> Self::IntoIter {
        self.inner.into_iter()
    }
}

fn show(xs: &[&Cmd], heading: &str) {
    println!("{}: {}", heading, xs.len());
}

struct Cmd {
    name: String,
    aliases: Vec<&'static str>,
}

impl Cmd {
    fn get_name(&self) -> &str {
        &self.name
    }
}

fn main() {
    let cmds = vec![
        Cmd { name: "add".into(), aliases: vec!["a"] },
        Cmd { name: "rm".into(), aliases: vec!["remove", "a"] },
    ];
    let mut subs = FlatSet::new();
    for sc in &cmds {
        assert!(subs.insert(sc.get_name()), "dup {}", sc.get_name());
        for alias in sc.aliases.iter() {
            if !subs.insert(alias) {
                println!("dup alias {}", alias);
            }
        }
    }
    println!("{:?}", subs);
    let headings = cmds
        .iter()
        .filter_map(|c| c.aliases.first().copied())
        .collect::<FlatSet<_>>();
    for h in headings.iter() {
        println!("heading {}", h);
    }
    let custom = cmds
        .iter()
        .filter_map(|c| c.aliases.first().copied())
        .collect::<FlatSet<_>>();
    if !custom.inner.is_empty() {
        for heading in custom {
            let xs = cmds
                .iter()
                .filter(|c| {
                    if let Some(h) = c.aliases.first() {
                        return *h == heading;
                    }
                    false
                })
                .collect::<Vec<_>>();
            if !xs.is_empty() {
                show(&xs, heading);
            }
        }
    }
    let mut all: Vec<&str> = vec!["first"];
    let extra = cmds.iter().map(|c| c.get_name()).collect::<FlatSet<_>>();
    all.extend(extra);
    println!("{:?}", all);
    let names = cmds.iter().map(|c| c.get_name()).collect::<FlatSet<_>>();
    println!("{:?} {}", names, names.inner.contains(&"rm"));
}
