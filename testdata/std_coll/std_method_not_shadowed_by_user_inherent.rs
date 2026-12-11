// A std method (`HashSet::insert` / `contains`) keeps typing its receiver when
// some user type has an inherent method of the same name (syn types define
// `insert`): only a user trait method could apply to a std receiver.
use std::collections::HashSet;

#[derive(PartialEq, Eq, Hash, Debug)]
enum Ty {
    Path(String),
    Never,
}
impl Clone for Ty {
    fn clone(&self) -> Self {
        match self {
            Ty::Path(s) => Ty::Path(s.clone()),
            Ty::Never => Ty::Never,
        }
    }
}

struct S<'a> {
    tys: &'a [Ty],
}
struct Other(Vec<u8>);
impl Other {
    fn insert(&mut self, x: u8) {
        self.0.push(x)
    }
    fn contains(&self, x: &u8) -> bool {
        self.0.contains(x)
    }
}
impl<'a> S<'a> {
    fn bounds(&self) -> Vec<Ty> {
        let mut out = Vec::new();
        let mut seen = HashSet::new();
        let mut pred = |ty: Ty| {
            if !seen.contains(&ty) {
                seen.insert(ty.clone());
                out.push(ty);
            }
        };
        for t in self.tys {
            pred(t.clone());
        }
        out
    }
}

fn main() {
    let tys = [Ty::Path("a".into()), Ty::Never, Ty::Path("a".into())];
    println!("{:?}", S { tys: &tys }.bounds());
    let mut o = Other(vec![]);
    o.insert(1);
    println!("{}", o.contains(&1));
}
