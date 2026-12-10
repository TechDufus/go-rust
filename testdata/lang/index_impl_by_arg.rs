// A type with Index<usize> and Index<&str> (regex Captures): c[1] and
// c["name"] each pick the impl matching the index type.
use std::ops::Index;

struct Caps {
    names: Vec<&'static str>,
    vals: Vec<String>,
}

impl Index<usize> for Caps {
    type Output = str;
    fn index(&self, i: usize) -> &str {
        &self.vals[i]
    }
}

impl<'n> Index<&'n str> for Caps {
    type Output = str;
    fn index(&self, name: &'n str) -> &str {
        let i = self.names.iter().position(|n| *n == name).unwrap();
        &self.vals[i]
    }
}

fn main() {
    let c = Caps { names: vec!["key", "val"], vals: vec!["a".to_string(), "b".to_string()] };
    println!("{} {} {} {}", &c[0], &c["val"], &c[1], &c["key"]);
    let k = "val";
    let i = 0usize;
    println!("{} {}", &c[k], &c[i]);
}
