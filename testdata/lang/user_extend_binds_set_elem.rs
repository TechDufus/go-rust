// `let mut s = FlatSet::new(); s.extend(group_members)` with a bounded
// `impl<T: Eq> Extend<T> for FlatSet<T>` and a `contains<Q>` taking a
// Borrow<Q> (clap's usage): the extend argument's items fix T.
use std::borrow::Borrow;
#[derive(Debug, Clone, PartialEq, Eq)]
struct Id(String);

#[derive(Debug)]
struct FlatSet<T> {
    inner: Vec<T>,
}

impl<T: PartialEq + Eq> FlatSet<T> {
    fn new() -> Self {
        Default::default()
    }
    fn insert(&mut self, value: T) -> bool {
        if self.inner.contains(&value) {
            return false;
        }
        self.inner.push(value);
        true
    }
    fn contains<Q: ?Sized>(&self, value: &Q) -> bool
    where
        T: std::borrow::Borrow<Q>,
        Q: Eq,
    {
        for existing in &self.inner {
            if existing.borrow() == value {
                return true;
            }
        }
        false
    }
}

impl<T: PartialEq + Eq> Default for FlatSet<T> {
    fn default() -> Self {
        Self { inner: Default::default() }
    }
}

impl<T: PartialEq + Eq> Extend<T> for FlatSet<T> {
    fn extend<I: IntoIterator<Item = T>>(&mut self, iter: I) {
        for value in iter {
            self.insert(value);
        }
    }
}

fn members(g: &str) -> Vec<Id> {
    g.split(',').map(|s| Id(s.to_string())).collect()
}

fn main() {
    let mut required_groups_members = FlatSet::new();
    let mut required_groups = FlatSet::new();
    for g in ["a,b", "b,c"] {
        let group_members = members(g);
        required_groups.insert(format!("<{g}>"));
        required_groups_members.extend(group_members);
    }
    println!("{:?}", required_groups);
    println!("{} {}", required_groups_members.contains(&Id("c".into())), required_groups_members.contains(&Id("z".into())));
    println!("{:?}", required_groups_members.inner);
}
