// Arc::<str>::from / Rc::from (owned copies) and Arc::clone keys in a map,
// with a user `impl From<Match> for &str` that is no candidate for &str args
// (regex-automata GroupInfo).
use std::collections::HashMap;
use std::sync::Arc;

pub struct Match<'h> {
    s: &'h str,
}

impl<'h> From<Match<'h>> for &'h str {
    fn from(m: Match<'h>) -> &'h str {
        m.s
    }
}

struct Info {
    name_to_index: HashMap<Arc<str>, usize>,
    index_to_name: Vec<Option<Arc<str>>>,
}

impl Info {
    fn add<N: AsRef<str>>(&mut self, maybe_name: Option<N>) {
        if let Some(name) = maybe_name {
            let name = Arc::<str>::from(name.as_ref());
            let len = name.len();
            self.name_to_index.insert(Arc::clone(&name), len);
            self.index_to_name.push(Some(name));
        } else {
            self.index_to_name.push(None);
        }
    }
}

fn main() {
    let mut i = Info { name_to_index: HashMap::new(), index_to_name: vec![] };
    i.add(Some("word"));
    i.add::<&str>(None);
    i.add(Some(String::from("year")));
    println!("{:?} {:?} {:?}", i.index_to_name, i.name_to_index.get("word"), i.name_to_index.get("year"));
    let m: &str = Match { s: "m" }.into();
    let r: std::rc::Rc<str> = std::rc::Rc::from("rc");
    let r2 = r.clone();
    println!("{} {} {}", m, r, r2);
}
