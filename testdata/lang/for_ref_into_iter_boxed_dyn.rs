// `for x in &arr` / `for x in get(&arr).unwrap()` where `&Arr: IntoIterator`
// with `type IntoIter = Box<dyn Iterator<Item = &String>>` (toml_edit's Array).
struct Arr {
    v: Vec<String>,
}

pub type ArrIter<'a> = Box<dyn Iterator<Item = &'a String> + 'a>;

impl Arr {
    fn iter(&self) -> ArrIter<'_> {
        Box::new(self.v.iter())
    }
}

impl<'s> IntoIterator for &'s Arr {
    type Item = &'s String;
    type IntoIter = ArrIter<'s>;
    fn into_iter(self) -> Self::IntoIter {
        self.iter()
    }
}

fn get(a: &Arr) -> Option<&Arr> {
    Some(a)
}

fn main() {
    let a = Arr { v: vec!["x".to_string(), "yy".to_string()] };
    for s in get(&a).unwrap() {
        println!("{} {}", s, s.len());
    }
    for s in &a {
        println!("{}", s.to_uppercase());
    }
}
