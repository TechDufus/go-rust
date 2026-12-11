// `impl Trait` nested in a parameter type (`&Vec<impl Display>`,
// `Option<impl AsRef<str>>`, `(impl Display, u8)`, `&[impl Display]`) is
// monomorphized per argument type like a top-level one, in fns and methods.
use std::fmt::Display;

fn show(v: &Vec<impl Display>) -> String {
    v.iter().map(|x| format!("{}", x)).collect::<Vec<_>>().join(",")
}
fn first(o: Option<impl AsRef<str>>) -> usize {
    o.map(|s| s.as_ref().len()).unwrap_or(0)
}
fn pair(p: (impl Display, u8)) -> String {
    format!("{}-{}", p.0, p.1)
}
fn sl(s: &[impl Display]) -> usize {
    s.len()
}

fn main() {
    let a = vec![1i32, 2, 3];
    let b = vec![4.5f64, 6.0];
    let c = vec!["x", "y"];
    println!("{} {} {}", show(&a), show(&b), show(&c));
    println!("{} {} {}", first(Some("abc")), first(Some(String::from("hello"))), first(None::<&str>));
    println!("{} {}", pair(('q', 1)), pair((2.5, 3)));
    println!("{} {}", sl(&a), sl(&[1u8, 2, 3, 4]));
    println!("{}", a.len() + b.len());
    extra();
}
struct P;
impl P {
    fn m(&self, v: &[impl Display], o: Option<impl AsRef<str>>) -> String {
        format!("{} {}", v.len(), o.map(|s| s.as_ref().to_string()).unwrap_or(String::new()))
    }
}
fn extra() {
    println!("{}", P.m(&[1, 2], Some("zz")));
    println!("{}", P.m(&["a"], None::<String>));
}
