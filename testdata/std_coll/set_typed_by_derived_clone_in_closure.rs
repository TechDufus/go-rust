// `let mut seen = HashSet::new();` typed only inside a closure by
// `seen.insert(ty.clone())`, where ty is a user type with #[derive(Clone)]
// (synstructure add_trait_bounds).
use std::collections::HashSet;

#[derive(Clone, PartialEq, Eq, Hash, Debug)]
struct Ty(String);

fn main() {
    let mut out = Vec::new();
    let mut seen = HashSet::new();
    let mut pred = |ty: Ty| {
        if !seen.contains(&ty) {
            seen.insert(ty.clone());
            out.push(ty);
        }
    };
    pred(Ty("a".into()));
    pred(Ty("b".into()));
    pred(Ty("a".into()));
    println!("{:?}", out);
}
